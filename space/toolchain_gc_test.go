package space

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lalternativefabrique/sklp/internal/toolchain"
)

func writeAged(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func ageDir(t *testing.T, dir string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(dir, at, at); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestCollectToolchainsDropsIdleVersionsAndKeepsTheLatestUsed(t *testing.T) {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	old := now.Add(-60 * 24 * time.Hour)
	cache := t.TempDir()
	goDir := filepath.Join(cache, "go")

	writeAged(t, filepath.Join(goDir, "1.25.0", "bin", "go"), old)
	ageDir(t, filepath.Join(goDir, "1.25.0", "bin"), old)
	ageDir(t, filepath.Join(goDir, "1.25.0"), old)
	writeAged(t, filepath.Join(goDir, "1.26.0", "bin", "go"), old)
	writeAged(t, filepath.Join(goDir, "1.26.0", toolchain.UsedMarker), now.Add(-time.Hour))
	writeAged(t, filepath.Join(goDir, "1.26.12", "bin", "go"), old)
	writeAged(t, filepath.Join(goDir, "1.26.12", toolchain.UsedMarker), now.Add(-2*time.Hour))

	writeAged(t, filepath.Join(cache, "zig", "0.13.0", "zig"), old)
	ageDir(t, filepath.Join(cache, "zig", "0.13.0"), old)

	res := collectToolchainsIn([]string{cache}, now, false)

	if len(res.Removed) != 1 || res.Removed[0].Path != filepath.Join(goDir, "1.25.0") {
		t.Fatalf("removed %+v, want only go/1.25.0", res.Removed)
	}
	for _, kept := range []string{"go/1.26.0", "go/1.26.12", "zig/0.13.0"} {
		if !exists(filepath.Join(cache, kept)) {
			t.Fatalf("%s was removed", kept)
		}
	}
}

func TestCollectToolchainsKeepsTheNewestEvenWhenEveryVersionIsIdle(t *testing.T) {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	cache := t.TempDir()
	writeAged(t, filepath.Join(cache, "node", "22.0.0", toolchain.UsedMarker), now.Add(-90*24*time.Hour))
	writeAged(t, filepath.Join(cache, "node", "24.0.0", toolchain.UsedMarker), now.Add(-40*24*time.Hour))

	res := collectToolchainsIn([]string{cache}, now, true)

	if len(res.Removed) != 1 || filepath.Base(res.Removed[0].Path) != "22.0.0" {
		t.Fatalf("removed %+v, want only node/22.0.0", res.Removed)
	}
	if !exists(filepath.Join(cache, "node", "22.0.0")) {
		t.Fatal("dry run removed a dir")
	}
}

func TestCollectIdleSharedDropsOnlyUnknownIdleEntries(t *testing.T) {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	old := now.Add(-60 * 24 * time.Hour)
	shared := t.TempDir()

	writeAged(t, filepath.Join(shared, "cargo-target", "debug", "a.rlib"), old)
	ageDir(t, filepath.Join(shared, "cargo-target", "debug"), old)
	ageDir(t, filepath.Join(shared, "cargo-target"), old)
	writeAged(t, filepath.Join(shared, "cef", "lib.so"), old)
	writeAged(t, filepath.Join(shared, "cef", "fresh"), now.Add(-time.Hour))
	writeAged(t, filepath.Join(shared, "go-build", "00", "x"), old)
	ageDir(t, filepath.Join(shared, "go-build", "00"), old)
	ageDir(t, filepath.Join(shared, "go-build"), old)

	res := collectIdleSharedIn(shared, now, false)

	if len(res.Removed) != 1 || filepath.Base(res.Removed[0].Path) != "cargo-target" {
		t.Fatalf("removed %+v, want only cargo-target", res.Removed)
	}
	if !exists(filepath.Join(shared, "cef")) || !exists(filepath.Join(shared, "go-build")) {
		t.Fatal("a used or known entry was removed")
	}
}
