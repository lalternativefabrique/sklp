//go:build linux

package imagebuild

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func keptLayer(t *testing.T, store *stepStore, key string, size string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(store.layer(key), "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.layer(key)+".size", []byte(size+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.layer(key)+".id", []byte("id-"+key+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	used := time.Now().Add(-age)
	if err := os.Chtimes(store.layer(key)+".size", used, used); err != nil {
		t.Fatal(err)
	}
}

func TestPruneStepStore_DropsTheLeastRecentlyUsedAndSparesLayersInUse(t *testing.T) {
	store := &stepStore{dir: t.TempDir()}
	keptLayer(t, store, "oldest-in-use", "100", 3*time.Hour)
	keptLayer(t, store, "old", "100", 2*time.Hour)
	keptLayer(t, store, "recent", "100", time.Hour)

	building := &stepStore{dir: store.dir}
	defer building.release()
	if _, id, err := building.hold("oldest-in-use"); err != nil || id == "" {
		t.Fatalf("hold: %q %v", id, err)
	}

	pruneStepStore(store.dir, 150)

	for key, want := range map[string]bool{"oldest-in-use": true, "old": false, "recent": false} {
		_, err := os.Stat(store.layer(key))
		if (err == nil) != want {
			t.Errorf("%s kept=%v, want %v", key, err == nil, want)
		}
	}
}

func TestStepStore_HoldAfterAPruneLocksTheFileNowAtThePath(t *testing.T) {
	store := &stepStore{dir: t.TempDir()}
	defer store.release()
	keptLayer(t, store, "k", "1", time.Hour)
	if !dropStepLayer(store.dir, "k") {
		t.Fatal("an unused layer was not dropped")
	}
	keptLayer(t, store, "k", "1", time.Hour)
	if _, id, err := store.hold("k"); err != nil || id == "" {
		t.Fatalf("hold: %q %v", id, err)
	}
	if dropStepLayer(store.dir, "k") {
		t.Fatal("a layer held by a build was dropped")
	}
}

func TestPruneStepStore_DropsTheLockOfAUnitThatNeverKeptItsLayer(t *testing.T) {
	store := &stepStore{dir: t.TempDir()}
	failed := &stepStore{dir: store.dir}
	if _, id, err := failed.hold("failed"); err != nil || id != "" {
		t.Fatalf("hold: %q %v", id, err)
	}
	running := &stepStore{dir: store.dir}
	defer running.release()
	if _, _, err := running.hold("running"); err != nil {
		t.Fatal(err)
	}
	failed.release()

	pruneStepStore(store.dir, stepCacheBudget)

	if _, err := os.Stat(store.layer("failed") + ".lock"); !os.IsNotExist(err) {
		t.Errorf("the lock of a unit that failed is still there: %v", err)
	}
	if _, err := os.Stat(store.layer("running") + ".lock"); err != nil {
		t.Errorf("the lock of a unit a build is running was removed: %v", err)
	}
}

func TestStepStore_ClaimIsRefusedWhileAnotherBuildKeepsOrUsesTheLayer(t *testing.T) {
	store := &stepStore{dir: t.TempDir()}
	a, b := &stepStore{dir: store.dir}, &stepStore{dir: store.dir}
	defer a.release()
	defer b.release()
	heldA, _, _ := a.hold("k")
	heldB, _, _ := b.hold("k")

	if !a.claim("k", heldA, "a", false) {
		t.Fatal("the first build could not claim a layer nobody kept")
	}
	if b.claim("k", heldB, "b", false) || b.claim("k", heldB, "b", true) {
		t.Fatal("a second build claimed a layer the first is keeping")
	}
	a.release()
	if !b.claim("k", heldB, "b", false) {
		t.Fatal("what a build that died left was not taken over")
	}

	keptLayer(t, store, "used", "1", time.Hour)
	heldA, _, _ = a.hold("used")
	heldB, _, _ = b.hold("used")
	if b.claim("used", heldB, "b", true) {
		t.Fatal("a refresh replaced a layer another build has stacked")
	}
	a.release()
	if !b.claim("used", heldB, "b", true) {
		t.Fatal("a refresh could not replace a layer nobody uses")
	}
	if _, err := os.Stat(store.layer("used")); !os.IsNotExist(err) {
		t.Errorf("the replaced layer is still there: %v", err)
	}
	_ = heldA
}
