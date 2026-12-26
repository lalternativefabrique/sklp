package notices

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lalternativefabrique/sklp/space/embed/meta"
)

const repo = "../.."

func TestCommittedNoticesMatchTheBinaries(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repo, "THIRD_PARTY_NOTICES"))
	if err != nil {
		t.Fatal(err)
	}
	inventory, _, _ := strings.Cut(string(b), "\nLICENSE TEXTS\n")
	programs, linked, ok := strings.Cut(inventory, "\nLINKED GO MODULES\n")
	if !ok {
		t.Fatal("THIRD_PARTY_NOTICES has no module list")
	}

	modules, err := Modules(repo)
	if err != nil {
		t.Fatal(err)
	}
	var want, got []string
	for _, m := range modules {
		want = append(want, m.String())
	}
	for _, line := range strings.Split(linked, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "The Go ") {
			got = append(got, line)
		}
	}
	for _, m := range want {
		if !slices.Contains(got, m) {
			t.Errorf("%s is linked but not listed", m)
		}
	}
	for _, m := range got {
		if !slices.Contains(want, m) {
			t.Errorf("%s is listed but not linked", m)
		}
	}

	for _, s := range meta.Sources {
		if len(s.Licenses) > 0 && !strings.Contains(programs, s.Title+" (in "+s.For+"): "+s.License) {
			t.Errorf("%s is embedded but not listed", s.Title)
		}
	}
	if t.Failed() {
		t.Log("run `go generate .` to refresh THIRD_PARTY_NOTICES")
	}
}

func TestArchiveTexts(t *testing.T) {
	dir := t.TempDir()
	writeArchive(t, filepath.Join(dir, "x.tar.gz"), map[string]string{
		"x-1/COPYING":             "gpl",
		"x-1/main.c":              "code",
		"x-1/vendor/a/LICENSE":    "mit",
		"x-1/vendor/a/license.go": "code",
	})

	got, err := archiveTexts(dir, meta.Source{Name: "x.tar.gz", Licenses: []string{"COPYING", "vendor/"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"gpl", "mit"}) {
		t.Errorf("texts = %q", got)
	}

	if _, err := archiveTexts(dir, meta.Source{Name: "x.tar.gz", Licenses: []string{"LICENSE"}}); err == nil {
		t.Error("a license text missing from the archive must fail")
	}
}

func writeArchive(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}
