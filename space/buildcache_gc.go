package space

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	buildCacheMountsDir = "buildcache"
	buildCacheUseLock   = "use.lock"
	buildCacheGCStamp   = "gc.stamp"

	baseImageIdle        = 7 * 24 * time.Hour
	baseImageBudget      = 12 << 30
	buildMountBudget     = 8 << 30
	buildCacheGCInterval = 6 * time.Hour
)

// BuildCacheGCOpts tunes one collection of an image-build cache root.
type BuildCacheGCOpts struct {
	DryRun bool
	// Due skips the pass when one ran within buildCacheGCInterval: measuring
	// the trees costs disk reads no build should pay every time.
	Due bool
	Now time.Time
}

// BuildCacheRemoval is one tree the collector dropped.
type BuildCacheRemoval struct {
	Name   string
	Size   int64
	Reason string
}

// BuildCacheGCResult reports a collection. Busy means a build held the cache,
// so nothing was looked at.
type BuildCacheGCResult struct {
	Removed    []BuildCacheRemoval
	FreedBytes int64
	Kept       int
	Busy       bool
	Skipped    bool
}

// HoldBuildCache keeps the collector away from root until release is called.
// Every build holds it: base images and toolchain caches are read all along a
// build, well after the call that prepared them.
func HoldBuildCache(root string) (release func(), err error) {
	f, err := lockBuildCache(root, unix.LOCK_SH)
	if err != nil {
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func lockBuildCache(root string, how int) (*os.File, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(root, buildCacheUseLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// CollectBuildCache bounds what image builds leave under root: a base image no
// build used for baseImageIdle goes, then the least recently used ones past
// baseImageBudget, and a toolchain cache past buildMountBudget is dropped
// whole for the next build to refill.
//
// It only runs while no build holds the cache. Nothing in a build pins a base
// image for its whole length, so the alternative is deleting a lowerdir under
// a running step.
func CollectBuildCache(root string, opts BuildCacheGCOpts) (BuildCacheGCResult, error) {
	var res BuildCacheGCResult
	if _, err := os.Stat(root); err != nil {
		return res, nil
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	stamp := filepath.Join(root, buildCacheGCStamp)
	if opts.Due {
		if info, err := os.Stat(stamp); err == nil && now.Sub(info.ModTime()) < buildCacheGCInterval {
			res.Skipped = true
			return res, nil
		}
	}
	lock, err := lockBuildCache(root, unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		res.Busy = true
		return res, nil
	}
	if err != nil {
		return res, err
	}
	defer lock.Close()

	if err := collectBaseImages(root, opts.DryRun, now, &res); err != nil {
		return res, err
	}
	if err := collectBuildMounts(root, opts.DryRun, &res); err != nil {
		return res, err
	}
	if !opts.DryRun {
		_ = os.WriteFile(stamp, nil, 0o644)
		_ = os.Chtimes(stamp, now, now)
	}
	return res, nil
}

type baseImageEntry struct {
	digest string
	size   int64
	used   time.Time
}

func collectBaseImages(root string, dryRun bool, now time.Time, res *BuildCacheGCResult) error {
	rootfsDir := filepath.Join(root, "rootfs")
	entries, err := os.ReadDir(rootfsDir)
	if err != nil {
		return nil
	}
	mounted := mountedLowerDigests(rootfsDir)
	var images []baseImageEntry
	var total int64
	for _, e := range entries {
		if !e.IsDir() || strings.HasSuffix(e.Name(), ".staging") {
			continue
		}
		if mounted[e.Name()] {
			res.Kept++
			continue
		}
		img := baseImageEntry{digest: e.Name(), size: dirSize(filepath.Join(rootfsDir, e.Name())), used: rootfsLastUsed(rootfsDir, e.Name())}
		images = append(images, img)
		total += img.size
	}
	sort.Slice(images, func(i, j int) bool { return images[i].used.Before(images[j].used) })

	refs := refsByDigest(root)
	for _, img := range images {
		var reason string
		switch {
		case now.Sub(img.used) >= baseImageIdle:
			reason = fmt.Sprintf("no build used it for %d days", int(baseImageIdle.Hours()/24))
		case total > baseImageBudget:
			reason = "base images over budget, least recently used"
		default:
			res.Kept++
			continue
		}
		if !dryRun {
			if err := removeImageGeneration(root, img.digest, refs[img.digest]); err != nil {
				return err
			}
		}
		total -= img.size
		res.Removed = append(res.Removed, BuildCacheRemoval{Name: "base image " + shortDigest(img.digest), Size: img.size, Reason: reason})
		res.FreedBytes += img.size
	}
	return nil
}

func collectBuildMounts(root string, dryRun bool, res *BuildCacheGCResult) error {
	dir := filepath.Join(root, buildCacheMountsDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		size := dirSize(path)
		if size <= buildMountBudget {
			continue
		}
		if !dryRun {
			if err := subidRemoveAll(path); err != nil {
				return fmt.Errorf("remove %s cache: %w", e.Name(), err)
			}
		}
		res.Removed = append(res.Removed, BuildCacheRemoval{Name: e.Name() + " cache", Size: size, Reason: "over budget, the next build refills it"})
		res.FreedBytes += size
	}
	return nil
}

// removeImageGeneration takes rootfs/<digest> with its config and the refs
// aimed at it: a ref left pointing at a vanished rootfs would be trusted by
// the next pull of that tag.
func removeImageGeneration(root, digest string, refs []string) error {
	if err := subidRemoveAll(filepath.Join(root, "rootfs", digest)); err != nil {
		return fmt.Errorf("remove rootfs %s: %w", digest, err)
	}
	if err := os.Remove(filepath.Join(root, "configs", digest+".json")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove config %s: %w", digest, err)
	}
	for _, ref := range refs {
		if err := os.Remove(filepath.Join(root, refCacheDir, ref)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove ref %s: %w", ref, err)
		}
	}
	return nil
}

// markRootfsUsed stamps the digest's lock file, which is the only record of
// when an extracted image last served: touching the tree itself would change
// the mtime of the root directory every container built on it sees.
func markRootfsUsed(cacheRoot, digest string) {
	now := time.Now()
	_ = os.Chtimes(filepath.Join(cacheRoot, "rootfs", digest+".lock"), now, now)
}

func rootfsLastUsed(rootfsDir, digest string) time.Time {
	var used time.Time
	for _, name := range []string{digest, digest + ".lock"} {
		if info, err := os.Stat(filepath.Join(rootfsDir, name)); err == nil && info.ModTime().After(used) {
			used = info.ModTime()
		}
	}
	return used
}

func shortDigest(digest string) string {
	if len(digest) > 12 {
		return digest[:12]
	}
	return digest
}

// BuildCacheUsage is the size of one part of an image-build cache root.
type BuildCacheUsage struct {
	Name    string
	Size    int64
	Entries int
}

// MeasureBuildCache sizes each part of the image-build cache under root.
func MeasureBuildCache(root string) []BuildCacheUsage {
	parts := []struct{ name, dir string }{
		{"base images", "rootfs"},
		{"kept base layers", baseBlobsDir},
		{"step layers", "stepcache"},
	}
	var out []BuildCacheUsage
	if root == "" {
		return out
	}
	for _, p := range parts {
		dir := filepath.Join(root, p.dir)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		n := 0
		for _, e := range entries {
			if p.dir != "rootfs" || (e.IsDir() && !strings.HasSuffix(e.Name(), ".staging")) {
				n++
			}
		}
		out = append(out, BuildCacheUsage{Name: p.name, Size: dirSize(dir), Entries: n})
	}
	mounts, _ := os.ReadDir(filepath.Join(root, buildCacheMountsDir))
	for _, m := range mounts {
		if !m.IsDir() {
			continue
		}
		if size := dirSize(filepath.Join(root, buildCacheMountsDir, m.Name())); size > 0 {
			out = append(out, BuildCacheUsage{Name: m.Name() + " cache", Size: size})
		}
	}
	return out
}
