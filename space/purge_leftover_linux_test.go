package space

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lalternativefabrique/sklp/internal/xdg"
)

func TestPurgeSpaceCacheDropsADataDirWhoseCacheDirIsGone(t *testing.T) {
	cache, data := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv(xdg.DataRootEnv, data)
	root, err := cacheRoot()
	if err != nil {
		t.Fatal(err)
	}
	vols := newScope("shop-production-restore", root).volumesRoot()
	if err := os.MkdirAll(filepath.Join(vols, "drill-postgres-scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !HasSpaceLeftovers("shop-production-restore") {
		t.Fatalf("a data dir alone is a leftover (volumes at %s)", vols)
	}
	if err := PurgeSpaceCache("shop-production-restore", false); err != nil {
		t.Fatal(err)
	}
	if HasSpaceLeftovers("shop-production-restore") {
		t.Fatalf("%s survived the purge", vols)
	}
}
