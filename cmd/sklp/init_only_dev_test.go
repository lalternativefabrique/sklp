package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lalternativefabrique/sklp/pipeline/reporter"
)

func TestInitOnlyDevWritesTheDevStackAlone(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "package.json"), []byte(`{"name":"app","scripts":{"dev":"vite"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := reporter.New(os.Stderr, reporter.Options{ASCII: true})
	if err := writeBaseline(repo, "stack", true, false, rep); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".sklp", "stack", "dev.yaml")); err != nil {
		t.Fatalf("dev.yaml: %v", err)
	}
	for _, rel := range []string{".sklp/space.yaml", ".sklp/pipelines"} {
		if _, err := os.Stat(filepath.Join(repo, rel)); !os.IsNotExist(err) {
			t.Fatalf("%s written with -only dev", rel)
		}
	}
}
