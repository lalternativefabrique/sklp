package space

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneBlobStore_DropsTheLeastRecentlyUsedUntilUnderBudget(t *testing.T) {
	store := t.TempDir()
	now := time.Now()
	for i, name := range []string{"oldest", "older", "recent"} {
		p := filepath.Join(store, name)
		if err := os.WriteFile(p, make([]byte, 100), 0o644); err != nil {
			t.Fatal(err)
		}
		used := now.Add(time.Duration(i-3) * time.Hour)
		if err := os.Chtimes(p, used, used); err != nil {
			t.Fatal(err)
		}
	}
	markBlobUsed(filepath.Join(store, "oldest"))

	if err := pruneBlobStore(store, 200); err != nil {
		t.Fatal(err)
	}
	for name, kept := range map[string]bool{"oldest": true, "older": false, "recent": true} {
		_, err := os.Stat(filepath.Join(store, name))
		if (err == nil) != kept {
			t.Errorf("%s kept=%v, want %v", name, err == nil, kept)
		}
	}
}

func TestKeepBaseBlobs_OnlyTheBuildCacheKeepsBlobs(t *testing.T) {
	cache := t.TempDir()
	if keptBlobStore(cache) != "" {
		t.Fatal("a cache no build asked for keeps the blobs of its pulls")
	}
	if err := KeepBaseBlobs(cache); err != nil {
		t.Fatal(err)
	}
	if keptBlobStore(cache) != filepath.Join(cache, baseBlobsDir) {
		t.Fatalf("kept store = %q", keptBlobStore(cache))
	}
}
