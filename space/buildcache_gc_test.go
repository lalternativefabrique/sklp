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

func TestCollectBuildCache_SizeAloneRemovesNothing(t *testing.T) {
	now := time.Now()
	root := buildCacheFixture(t, map[string]time.Time{"used": now.Add(-time.Hour)})
	for _, big := range []string{
		filepath.Join(root, "rootfs", "used", "layer"),
		filepath.Join(root, buildCacheMountsDir, "go-mod", "blob"),
	} {
		mustMkFile(t, big)
		if err := os.Truncate(big, 64<<30); err != nil {
			t.Fatal(err)
		}
	}
	at := now.Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(root, "rootfs", "used"), at, at); err != nil {
		t.Fatal(err)
	}

	res, err := CollectBuildCache(root, BuildCacheGCOpts{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 0 {
		t.Fatalf("removed on size alone: %v", res.Removed)
	}
}

func TestWipeBuildCacheLeavesARunningBuildAlone(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "stepcache"), 0o755); err != nil {
		t.Fatal(err)
	}
	release, err := HoldBuildCache(root)
	if err != nil {
		t.Fatal(err)
	}
	busy, err := WipeBuildCache(root, os.RemoveAll)
	if err != nil || !busy {
		t.Fatalf("busy = %v err = %v, want busy while a build holds the cache", busy, err)
	}
	if _, err := os.Stat(filepath.Join(root, "stepcache")); err != nil {
		t.Fatalf("a running build lost its cache: %v", err)
	}
	release()
	if busy, err = WipeBuildCache(root, os.RemoveAll); err != nil || busy {
		t.Fatalf("busy = %v err = %v once the build is done", busy, err)
	}
	if _, err := os.Stat(filepath.Join(root, "stepcache")); !os.IsNotExist(err) {
		t.Fatalf("stepcache survived the wipe: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, buildCacheUseLock)); err != nil {
		t.Fatalf("the lock file must stay for builds starting meanwhile: %v", err)
	}
}
