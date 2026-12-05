package space

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalImageInstalledFollowsTheStore(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	orig := subidChownTree
	t.Cleanup(func() { subidChownTree = orig })
	subidChownTree = func(string) error { return nil }
	ref := "bench/app:t1"
	if LocalImageInstalled(ref) {
		t.Fatal("nothing installed yet")
	}
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o644)
	root, _ := RuntimeCacheRoot()
	if err := InstallLocalImage(root, ref, "sha256:"+fakeDigest, []byte(`{}`), src); err != nil {
		t.Fatal(err)
	}
	if !LocalImageInstalled(ref) {
		t.Fatal("an installed image must be found")
	}
	if err := os.RemoveAll(filepath.Join(root, "rootfs", fakeDigest)); err != nil {
		t.Fatal(err)
	}
	if LocalImageInstalled(ref) {
		t.Error("a ref whose rootfs was cleaned away is not installed")
	}
}

const fakeDigest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
