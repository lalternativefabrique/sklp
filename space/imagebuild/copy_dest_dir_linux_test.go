//go:build linux

package imagebuild

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
)

func TestCopyInto_ExistingDestDirKeepsItsOwnerAndMode(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to own the destination as another user")
	}
	for name, ig := range map[string]*parse.Ignorer{"plain": nil, "dockerignore": parse.ParseDockerignore("node_modules\n")} {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			if err := os.Chmod(src, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "index.html"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			dst := filepath.Join(t.TempDir(), "app")
			if err := os.Mkdir(dst, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.Chown(dst, 1000, 1000); err != nil {
				t.Fatal(err)
			}

			if err := copyInto(stageFS{}, src, dst, "/app/", src, ig, t.TempDir()); err != nil {
				t.Fatalf("copyInto: %v", err)
			}

			fi, err := os.Stat(dst)
			if err != nil {
				t.Fatal(err)
			}
			st := fi.Sys().(*syscall.Stat_t)
			if st.Uid != 1000 || st.Gid != 1000 || fi.Mode().Perm() != 0o750 {
				t.Errorf("dest dir = %d:%d %o, want 1000:1000 750", st.Uid, st.Gid, fi.Mode().Perm())
			}
			if _, err := os.Stat(filepath.Join(dst, "index.html")); err != nil {
				t.Errorf("index.html not copied: %v", err)
			}
		})
	}
}

func TestCopyInto_NewDestDirTakesTheSourceMode(t *testing.T) {
	src := t.TempDir()
	if err := os.Chmod(src, 0o751); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "new")
	if err := copyInto(stageFS{}, src, dst, "/new/", src, nil, t.TempDir()); err != nil {
		t.Fatalf("copyInto: %v", err)
	}
	fi, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o751 {
		t.Errorf("new dest dir mode = %o, want 751", fi.Mode().Perm())
	}
}
