package sources

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lalternativefabrique/sklp/space/embed/meta"
)

func TestSourcesFollowTheEmbeddedVersions(t *testing.T) {
	want := map[string]bool{
		"slirp4netns-" + meta.SlirpVersion + ".tar.gz": false,
		"runc-" + meta.RuncVersion + ".tar.xz":         false,
	}
	for _, s := range meta.Sources {
		if _, ok := want[s.Name]; ok {
			want[s.Name] = true
		}
		if len(s.SHA256) != 64 {
			t.Errorf("%s: sha256 is not pinned", s.Name)
		}
		if !strings.HasPrefix(s.URL, "https://") {
			t.Errorf("%s: URL %q is not https", s.Name, s.URL)
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("meta.Sources has no %s: update it with the helper version", name)
		}
	}
}

func TestWriteTar(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.tar.gz"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	srcs := []meta.Source{{Name: "a.tar.gz", For: "tool 1.0"}}

	var first, second bytes.Buffer
	if err := WriteTar(&first, dir, srcs); err != nil {
		t.Fatal(err)
	}
	if err := WriteTar(&second, dir, srcs); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Error("two runs over the same archives differ")
	}

	tr := tar.NewReader(&first)
	h, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(tr)
	if h.Name != "tool 1.0/a.tar.gz" || string(body) != "source" {
		t.Errorf("entry = %q %q", h.Name, body)
	}

	if err := WriteTar(io.Discard, dir, []meta.Source{{Name: "missing"}}); err == nil {
		t.Error("a missing archive must fail the pack")
	}
}
