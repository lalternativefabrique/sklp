package space

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lalternativefabrique/sklp/internal/usage"

	"golang.org/x/sys/unix"
)

const (
	buildCacheMountsDir = "buildcache"
	buildCacheUseLock   = "use.lock"
	buildCacheGCStamp   = "gc.stamp"

	baseImageIdle        = 7 * 24 * time.Hour
	buildCacheGCInterval = 6 * time.Hour
)

// BuildCacheGCOpts tunes one collection of an image-build cache root.
type BuildCacheGCOpts struct {
	DryRun bool
	// Due skips the pass when one ran within buildCacheGCInterval.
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

// WipeBuildCache empties root unless a build holds it, in which case it
// reports busy and removes nothing. The lock file itself stays, so a build
// starting meanwhile still waits on the same lock.
func WipeBuildCache(root string, removeAll func(string) error) (busy bool, err error) {
	lock, err := lockBuildCache(root, unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Name() == buildCacheUseLock {
			continue
		}
		if err := removeAll(filepath.Join(root, e.Name())); err != nil {
			return false, err
		}
	}
	return false, nil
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

// CollectBuildCache removes the base images under root that no build used for
// baseImageIdle: a FROM that moved to another tag leaves its previous image
// behind, and nothing else ever takes it away. Size alone removes nothing, here
// or in the toolchain caches: a large cache in daily use is doing its job, and
// which of those to give up is the operator's call (`sklp clean`).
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
	if !opts.DryRun {
		_ = os.WriteFile(stamp, nil, 0o644)
		_ = os.Chtimes(stamp, now, now)
	}
	return res, nil
}

func collectBaseImages(root string, dryRun bool, now time.Time, res *BuildCacheGCResult) error {
	rootfsDir := filepath.Join(root, "rootfs")
	entries, err := os.ReadDir(rootfsDir)
	if err != nil {
		return nil
	}
	mounted := mountedLowerDigests(rootfsDir)
	refs := refsByDigest(root)
	for _, e := range entries {
		if !e.IsDir() || strings.HasSuffix(e.Name(), ".staging") {
			continue
		}
		digest := e.Name()
		if mounted[digest] || now.Sub(rootfsLastUsed(rootfsDir, digest)) < baseImageIdle {
			res.Kept++
			continue
		}
		size := dirSize(filepath.Join(rootfsDir, digest))
		if !dryRun {
			if err := removeImageGeneration(root, digest, refs[digest]); err != nil {
				return err
			}
		}
		res.Removed = append(res.Removed, BuildCacheRemoval{
			Name:   "base image " + shortDigest(digest),
			Size:   size,
			Reason: fmt.Sprintf("no build used it for %d days", int(baseImageIdle.Hours()/24)),
		})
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
	for _, side := range []string{digest + ".lock", digest + ".users"} {
		_ = os.Remove(filepath.Join(root, "rootfs", side))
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
	usage.Record(imageUsersFile(filepath.Join(cacheRoot, "rootfs"), digest))
}

func imageUsersFile(rootfsDir, digest string) string {
	return filepath.Join(rootfsDir, digest+".users")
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
