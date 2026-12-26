//go:build linux

package space

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lalternativefabrique/sklp/internal/usage"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
	"golang.org/x/sys/unix"
)

// ImageStore names where a cached image lives and which system uses it.
type ImageStore string

const (
	// StoreRuntime holds the images spaces, sklp dev and the CI runner base start from.
	StoreRuntime ImageStore = "dev+ci"
	// StorePublish holds the FROM images of the Dockerfiles sklp builds.
	StorePublish ImageStore = "publish"
	// StoreRunner holds one CI runner rootfs per space.yaml recipe.
	StoreRunner ImageStore = "ci runner"
)

// CachedImage is one image, or one CI runner, held on this machine.
type CachedImage struct {
	Store    ImageStore
	Refs     []string
	Digest   string
	Size     int64
	LastUsed time.Time
	Users    map[string]time.Time
	// InUse is true when a running space or build holds the image: rm refuses it.
	InUse bool
	root  string
	path  string
}

// ID is the handle `sklp image rm` takes: the short digest, or the runner hash.
func (c CachedImage) ID() string { return shortDigest(c.Digest) }

// Name is the image's first tag, or the runner's recipe label.
func (c CachedImage) Name() string {
	if len(c.Refs) == 0 {
		return "<untagged>"
	}
	return c.Refs[0]
}

// ListCachedImages lists the runtime store, the publish store under
// publishRoot and the CI runners, each entry sized and attributed.
func ListCachedImages(publishRoot string) ([]CachedImage, error) {
	runtimeRoot, err := cacheRoot()
	if err != nil {
		return nil, err
	}
	live, err := liveDigests(runtimeRoot)
	if err != nil {
		return nil, err
	}
	out := listImageStore(runtimeRoot, StoreRuntime, live)
	if publishRoot != "" {
		out = append(out, listImageStore(publishRoot, StorePublish, nil)...)
	}
	runners, err := scanRunnerEntries(runtimeRoot)
	if err != nil {
		return nil, err
	}
	for _, r := range runners {
		name := "runner"
		if r.Recipe != "" {
			name = "runner (space.yaml " + shortDigest(r.Recipe) + ")"
		}
		out = append(out, CachedImage{
			Store: StoreRunner, Refs: []string{name}, Digest: r.Hash, Size: r.Size,
			LastUsed: r.LastUsed, Users: usage.Read(filepath.Join(r.Path, runnerbuild.UsersFile)),
			InUse: r.Live, root: runtimeRoot, path: r.Path,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Size > out[j].Size })
	return out, nil
}

func listImageStore(root string, store ImageStore, live map[string]bool) []CachedImage {
	rootfsDir := filepath.Join(root, "rootfs")
	entries, err := os.ReadDir(rootfsDir)
	if err != nil {
		return nil
	}
	mounted := mountedLowerDigests(rootfsDir)
	refs := refsByDigest(root)
	var out []CachedImage
	for _, e := range entries {
		if !e.IsDir() || strings.HasSuffix(e.Name(), ".staging") {
			continue
		}
		digest := e.Name()
		img := CachedImage{
			Store: store, Digest: digest, root: root, path: filepath.Join(rootfsDir, digest),
			LastUsed: rootfsLastUsed(rootfsDir, digest),
			Users:    usage.Read(imageUsersFile(rootfsDir, digest)),
			InUse:    live[digest] || mounted[digest],
		}
		for _, key := range refs[digest] {
			img.Refs = append(img.Refs, refDisplayName(root, key))
		}
		sort.Strings(img.Refs)
		out = append(out, img)
	}
	var wg sync.WaitGroup
	for i := range out {
		wg.Add(1)
		go func(c *CachedImage) {
			defer wg.Done()
			c.Size = dirSize(c.path)
			if c.Store == StoreRuntime {
				for _, cp := range spaceCopiesOf(c.root, c.Digest) {
					c.Size += dirSize(cp)
				}
			}
		}(&out[i])
	}
	wg.Wait()
	return out
}

// refDisplayName turns a refs/ key (sanitized ref + arch) back into repo:tag
// using the repository recorded next to the digest.
func refDisplayName(root, key string) string {
	_, repo := readCachedPointer(root, key)
	name := key
	if i := strings.LastIndex(name, "-"); i > 0 {
		name = name[:i]
	}
	if repo != "" {
		if tag, ok := strings.CutPrefix(name, sanitizeRef(repo)+"_"); ok {
			name = repo + ":" + tag
		}
	}
	for _, p := range []string{"docker.io/library/", "docker.io/"} {
		if strings.HasPrefix(name, p) {
			return strings.TrimPrefix(name, p)
		}
	}
	return name
}

// ErrImageInUse is returned by RemoveCachedImage for an image a running space,
// build or CI run still holds.
var ErrImageInUse = errors.New("in use")

// RemoveCachedImage deletes one listed image with its tags, config and space
// copies, or one runner rootfs. It re-checks liveness first: the list may be
// stale by the time the operator acts on it.
func RemoveCachedImage(c CachedImage) error {
	switch c.Store {
	case StoreRunner:
		if runnerbuild.IsLocked(c.path) || runnerEntryMounted(mountedRunnerPaths(), c.path) {
			return ErrImageInUse
		}
		return subidRemoveAll(c.path)
	case StorePublish:
		lock, err := lockBuildCache(c.root, unix.LOCK_EX|unix.LOCK_NB)
		if err != nil {
			return fmt.Errorf("a build holds the publish cache, retry when it ends: %w", ErrImageInUse)
		}
		defer lock.Close()
		if mountedLowerDigests(filepath.Join(c.root, "rootfs"))[c.Digest] {
			return ErrImageInUse
		}
		return removeImageGeneration(c.root, c.Digest, refsByDigest(c.root)[c.Digest])
	default:
		live, err := liveDigests(c.root)
		if err != nil {
			return err
		}
		if live[c.Digest] || mountedLowerDigests(filepath.Join(c.root, "rootfs"))[c.Digest] {
			return ErrImageInUse
		}
		for _, cp := range spaceCopiesOf(c.root, c.Digest) {
			if err := subidRemoveAll(cp); err != nil {
				return fmt.Errorf("remove space copy %s: %w", cp, err)
			}
		}
		return removeImageGeneration(c.root, c.Digest, refsByDigest(c.root)[c.Digest])
	}
}
