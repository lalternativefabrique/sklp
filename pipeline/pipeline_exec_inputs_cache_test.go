package pipeline

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runSourcePipeline(t *testing.T, dir, path string) string {
	t.Helper()
	p, err := LoadPipeline(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if _, err := RunPipeline(context.Background(), p, PipelineRunOptions{RepoPath: dir, Stdout: &stdout, Stderr: &stderr}); err != nil {
		t.Fatalf("RunPipeline: %v\n%s", err, stderr.String())
	}
	return stdout.String() + stderr.String()
}

func TestRunPipeline_AStepWithoutInputsRerunsAfterItsSourcesChange(t *testing.T) {
	dir := t.TempDir()
	path := writePipelineYAML(t, dir, `
version: 1
kind: pipeline
steps:
  - name: swagger
    run: cat src.txt
  - name: client
    depends_on: [swagger]
    run: cat src.txt > client.txt
`)
	src := filepath.Join(dir, "src.txt")
	for _, v := range []string{"endpoint-v1\n", "endpoint-v2\n"} {
		if err := os.WriteFile(src, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
		out := runSourcePipeline(t, dir, path)
		got, _ := os.ReadFile(filepath.Join(dir, "client.txt"))
		if string(got) != v {
			t.Fatalf("client.txt = %q after the source became %q: the step was replayed\n%s", got, v, out)
		}
	}
}

func TestRunPipeline_AStepWithInputsIsServedFromTheCacheWhileTheyAreUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := writePipelineYAML(t, dir, `
version: 1
kind: pipeline
steps:
  - name: generate
    inputs: [src.txt]
    run: cat src.txt; echo ran >> runs.log
`)
	src := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(src, []byte("endpoint-v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSourcePipeline(t, dir, path)
	runSourcePipeline(t, dir, path)
	if err := os.WriteFile(src, []byte("endpoint-v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := runSourcePipeline(t, dir, path); !strings.Contains(out, "endpoint-v2") {
		t.Fatalf("a changed input did not rerun the step:\n%s", out)
	}
	runs, _ := os.ReadFile(filepath.Join(dir, "runs.log"))
	if n := strings.Count(string(runs), "ran"); n != 2 {
		t.Fatalf("step ran %d times, want 2 (the unchanged second run is a cache hit)", n)
	}
}
