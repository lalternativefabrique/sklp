package spacenet

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSetAsideBusyUpperLeavesAFreshPairInPlace(t *testing.T) {
	root := t.TempDir()
	upper, work := filepath.Join(root, "upper"), filepath.Join(root, "work")
	for _, d := range []string{upper, work} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(upper, "jetstream"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	aside, err := setAsideBusyUpper(upper, work, time.Date(2026, 12, 17, 10, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if aside != upper+".busy-20261217T103000" {
		t.Fatalf("aside = %q", aside)
	}
	if _, err := os.Stat(filepath.Join(aside, "jetstream")); err != nil {
		t.Fatalf("the old writable layer must be kept aside: %v", err)
	}
	for _, d := range []string{upper, work} {
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) != 0 {
			t.Fatalf("%s must be a fresh empty dir (entries %v, err %v)", d, entries, err)
		}
	}
	if _, err := os.Stat(work + ".busy-20261217T103000"); err != nil {
		t.Fatalf("the old workdir must be set aside too: %v", err)
	}
}
