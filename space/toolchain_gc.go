package space

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lalternativefabrique/sklp/internal/toolchain"
)

const staleCacheAge = 30 * 24 * time.Hour

type StaleCacheEntry struct {
	Path     string
	Size     int64
	LastUsed time.Time
}

type StaleCacheResult struct {
	Removed    []StaleCacheEntry
	FreedBytes int64
	Errors     map[string]error
}

// ToolchainCacheDirs lists the toolchain caches pipelines install into: the
// host one and the one CI runs share under ci-toolcache.
func ToolchainCacheDirs() []string {
	var dirs []string
	if v := os.Getenv("SKLP_TOOLS_CACHE"); v != "" {
		dirs = append(dirs, v)
	} else if base, err := userCacheBase(); err == nil {
		dirs = append(dirs, filepath.Join(base, "sklp", "tools"))
	}
	if root, err := cacheRoot(); err == nil {
		dirs = append(dirs, filepath.Join(root, toolcacheDirName, toolcacheShared, "sklp-tools"))
	}
	return dirs
}

func userCacheBase() (string, error) {
	if v := os.Getenv("XDG_CACHE_HOME"); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache"), nil
}

// CollectToolchains removes toolchain versions no pipeline resolved for 30
// days. The most recently used version of each tool always stays.
func CollectToolchains(dirs []string, dry bool) StaleCacheResult {
	return collectToolchainsIn(dirs, time.Now(), dry)
}

func collectToolchainsIn(dirs []string, now time.Time, dry bool) StaleCacheResult {
	res := StaleCacheResult{Errors: map[string]error{}}
	for _, dir := range dirs {
		for _, tool := range visibleSubdirs(dir) {
			versions := visibleSubdirs(tool)
			if len(versions) < 2 {
				continue
			}
			used := make(map[string]time.Time, len(versions))
			for _, v := range versions {
				used[v] = versionLastUsed(v)
			}
			sort.Slice(versions, func(i, j int) bool { return used[versions[i]].After(used[versions[j]]) })
			for _, v := range versions[1:] {
				if now.Sub(used[v]) < staleCacheAge {
					continue
				}
				res.remove(StaleCacheEntry{Path: v, Size: dirBytes(v), LastUsed: used[v]}, dry)
			}
		}
	}
	return res
}

func versionLastUsed(versionDir string) time.Time {
	if fi, err := os.Stat(filepath.Join(versionDir, toolchain.UsedMarker)); err == nil {
		return fi.ModTime()
	}
	if fi, err := os.Stat(versionDir); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

// CollectIdleShared removes entries of the CI shared cache that no CI run
// creates any more and that nothing wrote to for 30 days.
func CollectIdleShared(dry bool) (StaleCacheResult, error) {
	root, err := cacheRoot()
	if err != nil {
		return StaleCacheResult{}, err
	}
	return collectIdleSharedIn(filepath.Join(root, toolcacheDirName, toolcacheShared), time.Now(), dry), nil
}

func collectIdleSharedIn(shared string, now time.Time, dry bool) StaleCacheResult {
	res := StaleCacheResult{Errors: map[string]error{}}
	known := map[string]bool{}
	for _, sub := range sharedCacheSubdirs {
		top, _, _ := strings.Cut(sub, "/")
		known[top] = true
	}
	for _, entry := range visibleSubdirs(shared) {
		if known[filepath.Base(entry)] {
			continue
		}
		last, ok := newestWrite(entry, now.Add(-staleCacheAge))
		if !ok || now.Sub(last) < staleCacheAge {
			continue
		}
		res.remove(StaleCacheEntry{Path: entry, Size: dirBytes(entry), LastUsed: last}, dry)
	}
	return res
}

var errRecentWrite = errors.New("recent write")

// newestWrite reports the latest mtime under dir. It stops early once a write
// after cutoff shows up, and reports false when part of the tree is unreadable.
func newestWrite(dir string, cutoff time.Time) (time.Time, bool) {
	var newest time.Time
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
		if newest.After(cutoff) {
			return errRecentWrite
		}
		return nil
	})
	if errors.Is(err, errRecentWrite) {
		return newest, true
	}
	return newest, err == nil
}

func visibleSubdirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func (r *StaleCacheResult) remove(e StaleCacheEntry, dry bool) {
	if !dry {
		if err := subidRemoveAll(e.Path); err != nil {
			r.Errors[e.Path] = err
			return
		}
	}
	r.Removed = append(r.Removed, e)
	r.FreedBytes += e.Size
}
