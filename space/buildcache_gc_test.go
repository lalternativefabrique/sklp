package space

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func buildCacheFixture(t *testing.T, used map[string]time.Time) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "imagebuild")
	for digest, at := range used {
		mustMkFile(t, filepath.Join(root, "rootfs", digest, ".extracted"))
		mustMkFile(t, filepath.Join(root, "configs", digest+".json"))
		lock := filepath.Join(root, "rootfs", digest+".lock")
		mustMkFile(t, lock)
		for _, p := range []string{lock, filepath.Join(root, "rootfs", digest)} {
			if err := os.Chtimes(p, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func extracted(root, digest string) bool {
	_, err := os.Stat(filepath.Join(root, "rootfs", digest, ".extracted"))
	return err == nil
}

func TestCollectBuildCache_DropsBaseImageNoBuildUsedForAWeek(t *testing.T) {
	now := time.Now()
	root := buildCacheFixture(t, map[string]time.Time{
		"old":   now.Add(-8 * 24 * time.Hour),
		"fresh": now.Add(-time.Hour),
	})
	writeCachedDigest(root, "docker.io/library/golang:1.26.11-alpine", "amd64", "old")

	res, err := CollectBuildCache(root, BuildCacheGCOpts{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if extracted(root, "old") || !extracted(root, "fresh") {
		t.Fatalf("want old gone and fresh kept, removed=%v", res.Removed)
	}
	if _, err := os.Stat(filepath.Join(root, "configs", "old.json")); !os.IsNotExist(err) {
		t.Fatal("config of the removed image is still there")
	}
	if got := readCachedDigest(root, "docker.io/library/golang:1.26.11-alpine", "amd64"); got != "" {
		t.Fatalf("ref still points at the removed image: %q", got)
	}
}

func TestCollectBuildCache_UseMarkOutlivesExtractionDate(t *testing.T) {
	now := time.Now()
	root := buildCacheFixture(t, map[string]time.Time{"base": now.Add(-30 * 24 * time.Hour)})
	markRootfsUsed(root, "base")

	if _, err := CollectBuildCache(root, BuildCacheGCOpts{Now: now}); err != nil {
		t.Fatal(err)
	}
	if !extracted(root, "base") {
		t.Fatal("a base image used today was collected on its extraction date")
	}
}

func TestCollectBuildCache_LeavesEverythingWhileABuildHoldsTheCache(t *testing.T) {
	now := time.Now()
	root := buildCacheFixture(t, map[string]time.Time{"old": now.Add(-30 * 24 * time.Hour)})
	release, err := HoldBuildCache(root)
	if err != nil {
		t.Fatal(err)
	}

	res, err := CollectBuildCache(root, BuildCacheGCOpts{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Busy || !extracted(root, "old") {
		t.Fatalf("collected under a running build: busy=%v", res.Busy)
	}

	release()
	if _, err := CollectBuildCache(root, BuildCacheGCOpts{Now: now}); err != nil {
		t.Fatal(err)
	}
	if extracted(root, "old") {
		t.Fatal("idle image kept once the build released the cache")
	}
}

func TestCollectBuildCache_DueRunsOncePerInterval(t *testing.T) {
	now := time.Now()
	root := buildCacheFixture(t, map[string]time.Time{"fresh": now})
	if res, err := CollectBuildCache(root, BuildCacheGCOpts{Due: true, Now: now}); err != nil || res.Skipped {
		t.Fatalf("first pass: skipped=%v err=%v", res.Skipped, err)
	}
	res, err := CollectBuildCache(root, BuildCacheGCOpts{Due: true, Now: now.Add(time.Hour)})
	if err != nil || !res.Skipped {
		t.Fatalf("second pass an hour later: skipped=%v err=%v", res.Skipped, err)
	}
	res, err = CollectBuildCache(root, BuildCacheGCOpts{Due: true, Now: now.Add(buildCacheGCInterval + time.Minute)})
	if err != nil || res.Skipped {
		t.Fatalf("pass after the interval: skipped=%v err=%v", res.Skipped, err)
	}
}

func TestCollectBuildCache_DryRunRemovesNothing(t *testing.T) {
	now := time.Now()
	root := buildCacheFixture(t, map[string]time.Time{"old": now.Add(-30 * 24 * time.Hour)})
	res, err := CollectBuildCache(root, BuildCacheGCOpts{DryRun: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 || !extracted(root, "old") {
		t.Fatalf("dry run: removed=%v, still extracted=%v", res.Removed, extracted(root, "old"))
	}
}

func TestCollectBuildCache_DropsToolchainCachePastBudget(t *testing.T) {
	root := filepath.Join(t.TempDir(), "imagebuild")
	big := filepath.Join(root, buildCacheMountsDir, "go-mod", "blob")
	mustMkFile(t, big)
	if err := os.Truncate(big, buildMountBudget+1); err != nil {
		t.Fatal(err)
	}
	mustMkFile(t, filepath.Join(root, buildCacheMountsDir, "go-build", "small"))

	res, err := CollectBuildCache(root, BuildCacheGCOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, buildCacheMountsDir, "go-mod")); !os.IsNotExist(err) {
		t.Fatalf("go-mod past its budget was kept, removed=%v", res.Removed)
	}
	if _, err := os.Stat(filepath.Join(root, buildCacheMountsDir, "go-build", "small")); err != nil {
		t.Fatal("go-build under its budget was dropped")
	}
}

func TestCollectBuildCache_PastBudgetDropsLeastRecentlyUsedFirst(t *testing.T) {
	now := time.Now()
	used := map[string]time.Time{
		"oldest": now.Add(-3 * time.Hour),
		"middle": now.Add(-2 * time.Hour),
		"newest": now.Add(-time.Hour),
	}
	root := buildCacheFixture(t, used)
	for digest, at := range used {
		layer := filepath.Join(root, "rootfs", digest, "layer")
		mustMkFile(t, layer)
		if err := os.Truncate(layer, baseImageBudget/2-1024); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(filepath.Join(root, "rootfs", digest), at, at); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := CollectBuildCache(root, BuildCacheGCOpts{Now: now}); err != nil {
		t.Fatal(err)
	}
	if extracted(root, "oldest") || !extracted(root, "middle") || !extracted(root, "newest") {
		t.Fatalf("oldest=%v middle=%v newest=%v, want only oldest gone",
			extracted(root, "oldest"), extracted(root, "middle"), extracted(root, "newest"))
	}
}
