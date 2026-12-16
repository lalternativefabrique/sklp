//go:build linux

package space

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/lalternativefabrique/sklp/internal/usage"
)

func TestListCachedImages_NamesTagsAndUsersPerStore(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	runtimeRoot := filepath.Join(cache, "sklp", "embedded-runtime")
	mustMkFile(t, filepath.Join(runtimeRoot, "rootfs", "aaaa1111bbbb", ".extracted"))
	writeCachedDigest(runtimeRoot, "docker.io/library/postgres:16-alpine", "amd64", "aaaa1111bbbb")

	publish := buildCacheFixture(t, map[string]time.Time{"cccc2222dddd": time.Now()})
	writeCachedDigest(publish, "docker.io/library/golang:1.26.12-alpine", "amd64", "cccc2222dddd")
	usage.SetOwnerFromDir(t.TempDir())
	if err := os.WriteFile(imageUsersFile(filepath.Join(publish, "rootfs"), "cccc2222dddd"), []byte(`{"kaiin":"2026-12-16T08:00:00Z"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	imgs, err := ListCachedImages(publish)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]CachedImage{}
	for _, img := range imgs {
		got[img.Name()] = img
	}
	pg, ok := got["postgres:16-alpine"]
	if !ok || pg.Store != StoreRuntime {
		t.Fatalf("postgres must be listed in the dev+ci store: %+v", imgs)
	}
	golang, ok := got["golang:1.26.12-alpine"]
	if !ok || golang.Store != StorePublish {
		t.Fatalf("golang must be listed in the publish store: %+v", imgs)
	}
	if _, ok := golang.Users["kaiin"]; !ok {
		t.Errorf("the recorded user must be listed: %+v", golang.Users)
	}
}

func TestRemoveCachedImage_DropsTagsAndRefusesAMountedRunner(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	publish := buildCacheFixture(t, map[string]time.Time{"cccc2222dddd": time.Now()})
	writeCachedDigest(publish, "docker.io/library/golang:1.26.11-alpine", "amd64", "cccc2222dddd")

	imgs, err := ListCachedImages(publish)
	if err != nil || len(imgs) != 1 {
		t.Fatalf("list: %v %+v", err, imgs)
	}
	if err := RemoveCachedImage(imgs[0]); err != nil {
		t.Fatal(err)
	}
	if extracted(publish, "cccc2222dddd") {
		t.Error("rootfs still there")
	}
	if len(refsByDigest(publish)) != 0 {
		t.Error("a tag still points at the removed image")
	}

	runtimeRoot := filepath.Join(cache, "sklp", "embedded-runtime")
	runner := filepath.Join(runtimeRoot, "runner", "abcdef123456")
	mustMkFile(t, filepath.Join(runner, "rootfs", "bin", "sh"))
	if err := os.WriteFile(filepath.Join(runner, ".lock"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	imgs, _ = ListCachedImages("")
	if len(imgs) != 1 || imgs[0].Store != StoreRunner || !imgs[0].InUse {
		t.Fatalf("a runner held by a live pid must list as in use: %+v", imgs)
	}
	if err := RemoveCachedImage(imgs[0]); !errors.Is(err, ErrImageInUse) {
		t.Errorf("rm of a held runner: got %v, want ErrImageInUse", err)
	}
}
