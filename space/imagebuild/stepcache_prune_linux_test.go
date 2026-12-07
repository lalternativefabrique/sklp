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
	if kept, err := building.hold("oldest-in-use"); err != nil || !kept {
		t.Fatalf("hold: %v %v", kept, err)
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
	if kept, err := store.hold("k"); err != nil || !kept {
		t.Fatalf("hold: %v %v", kept, err)
	}
	if dropStepLayer(store.dir, "k") {
		t.Fatal("a layer held by a build was dropped")
	}
}

func TestPruneStepStore_DropsTheLockOfAUnitThatNeverKeptItsLayer(t *testing.T) {
	store := &stepStore{dir: t.TempDir()}
	failed := &stepStore{dir: store.dir}
	if kept, err := failed.hold("failed"); err != nil || kept {
		t.Fatalf("hold: %v %v", kept, err)
	}
	running := &stepStore{dir: store.dir}
	defer running.release()
	if _, err := running.hold("running"); err != nil {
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
