package runnerbuild

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestOrphanStepBundles(t *testing.T) {
	root := t.TempDir()
	mk := func(name, owner string, age time.Duration) {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if owner != "" {
			if err := os.WriteFile(filepath.Join(dir, stepOwnerFile), []byte(owner), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		then := time.Now().Add(-age)
		_ = os.Chtimes(dir, then, then)
	}
	mk("stepbundle-live", strconv.Itoa(os.Getpid()), 30*time.Hour)
	mk("stepbundle-dead", strconv.Itoa(1<<30), time.Minute)
	mk("stepbundle-old", "", 21*time.Hour)
	mk("stepbundle-fresh", "", time.Minute)
	mk("rootfs", "", 30*time.Hour)

	got, err := orphanStepBundles(root, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"stepbundle-dead": true, "stepbundle-old": true}
	if len(got) != len(want) {
		t.Fatalf("orphans = %v, want %v", got, want)
	}
	for _, g := range got {
		if !want[filepath.Base(g)] {
			t.Fatalf("orphans = %v: %s must be kept", got, g)
		}
	}
}

func TestStepOwnedByALiveSklpIsNotAnOrphan(t *testing.T) {
	dir := t.TempDir()
	if err := writeStepOwner(dir); err != nil {
		t.Fatal(err)
	}
	if stepOrphaned(dir, time.Now()) {
		t.Fatal("a step owned by a live sklp is not an orphan")
	}
}
