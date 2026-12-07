package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lalternativefabrique/sklp/pipeline/reporter"
)

func TestInitOnlyDevWritesTheSpaceAndTheDevStackButNoCI(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "package.json"), []byte(`{"name":"app","scripts":{"dev":"vite"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := reporter.New(os.Stderr, reporter.Options{ASCII: true})
	if err := writeBaseline(repo, "stack", true, false, rep); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{".sklp/stack/dev.yaml", ".sklp/space.yaml"} {
		if _, err := os.Stat(filepath.Join(repo, rel)); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, ".sklp", "pipelines")); !os.IsNotExist(err) {
		t.Fatal("a CI draft was written with -only dev")
	}
	space, _ := os.ReadFile(filepath.Join(repo, ".sklp", "space.yaml"))
	if !strings.Contains(string(space), `node: "lts"`) {
		t.Fatalf("the space of an npm project has no node:\n%s", space)
	}
}
