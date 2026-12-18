package toolchain

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMarkUsedStampsTheVersionDir(t *testing.T) {
	cache := t.TempDir()
	bin := filepath.Join(cache, "go", "1.26.12", "linux-amd64", "go", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	MarkUsed(cache, bin)
	if _, err := os.Stat(filepath.Join(cache, "go", "1.26.12", UsedMarker)); err != nil {
		t.Fatalf("marker not written: %v", err)
	}
}

func TestMarkUsedIgnoresABinOutsideTheCache(t *testing.T) {
	cache := t.TempDir()
	MarkUsed(cache, "/usr/local/go/bin")
	entries, _ := os.ReadDir(cache)
	if len(entries) != 0 {
		t.Fatalf("wrote into the cache for a host binary: %v", entries)
	}
}
