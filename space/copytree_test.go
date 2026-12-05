package space

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A rootless build chowns dirs to subuids this process is not, leaving them
// unreadable — /var/lib/pgbackrest is the case that surfaced it. A dir with no
// u+x reproduces the same walk failure without needing a uid map.
func TestCopyTreeCopiesUntraversableDir(t *testing.T) {
	src := t.TempDir()
	deep := filepath.Join(src, "var", "lib", "pgbackrest")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "keep"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(src, "var", "lib")
	if err := os.Chmod(locked, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	// The escalation forks self into a userns, which the test binary cannot do
	// (it never runs MaybeRunSubidRemove). Ownership is not what this case is
	// about — the dir is ours — so stub it to the plain path.
	orig := subidChownTree
	t.Cleanup(func() { subidChownTree = orig })
	subidChownTree = func(string) error { return nil }

	dst := filepath.Join(t.TempDir(), "out")
	if err := copyTree(src, dst); err != nil {
		t.Fatalf("copyTree: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "var", "lib", "pgbackrest", "keep"))
	if err != nil {
		t.Fatalf("file under an untraversable dir was not copied: %v", err)
	}
	if string(got) != "data" {
		t.Fatalf("content: got %q", got)
	}
}

func TestCopyTreeKeepsFifos(t *testing.T) {
	orig := subidChownTree
	t.Cleanup(func() { subidChownTree = orig })
	subidChownTree = func(string) error { return nil }
	src := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(src, "fifo"), 0o640); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(filepath.Join(dst, "fifo"))
	if err != nil || fi.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("fifo not copied: %v %v", fi, err)
	}
}

func TestCopyTreeKeepsHardlinksAndSetuid(t *testing.T) {
	orig := subidChownTree
	t.Cleanup(func() { subidChownTree = orig })
	subidChownTree = func(string) error { return nil }
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "a"), []byte("x"), 0o755)
	if err := os.Link(filepath.Join(src, "a"), filepath.Join(src, "b")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "a"), 0o755|os.ModeSetuid); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	a, _ := os.Stat(filepath.Join(dst, "a"))
	b, _ := os.Stat(filepath.Join(dst, "b"))
	if !os.SameFile(a, b) {
		t.Error("hardlinked files were copied apart")
	}
	if a.Mode()&os.ModeSetuid == 0 {
		t.Errorf("setuid bit lost: %v", a.Mode())
	}
}

func TestCopyTreeKeepsModesPastTheUmask(t *testing.T) {
	orig := subidChownTree
	t.Cleanup(func() { subidChownTree = orig })
	subidChownTree = func(string) error { return nil }
	src := t.TempDir()
	tmp := filepath.Join(src, "tmp")
	os.Mkdir(tmp, 0o700)
	if err := os.Chmod(tmp, 0o777|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(src, "shared")
	os.WriteFile(f, []byte("x"), 0o600)
	os.Chmod(f, 0o666)
	dst := filepath.Join(t.TempDir(), "out")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(dst, "tmp")); fi.Mode()&(os.ModePerm|os.ModeSticky) != 0o777|os.ModeSticky {
		t.Errorf("/tmp-like dir: got %v, want drwxrwxrwt", fi.Mode())
	}
	if fi, _ := os.Stat(filepath.Join(dst, "shared")); fi.Mode().Perm() != 0o666 {
		t.Errorf("world-writable file: got %v", fi.Mode())
	}
}
