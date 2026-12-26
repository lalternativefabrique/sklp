//go:build linux

package spacenet

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChownTreeKeepsSetuid(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "suid")
	os.WriteFile(p, []byte("x"), 0o755)
	if err := os.Chmod(p, 0o755|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	if err := chownTree(dir, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode()&os.ModeSetuid == 0 {
		t.Errorf("chown cleared setuid: %v", fi.Mode())
	}
}
