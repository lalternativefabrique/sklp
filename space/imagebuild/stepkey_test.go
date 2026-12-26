package imagebuild

import (
	"os"
	"path/filepath"
	"testing"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func sourcesDigest(t *testing.T, root string, ig *parse.Ignorer, srcs ...string) string {
	t.Helper()
	d, err := contextSourcesDigest(root, srcs, ig)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestStepKey_ChangesWithEveryInputOfTheStep(t *testing.T) {
	base := stepState{Parent: "p", User: "node", Workdir: "/app", Env: []string{"A=1", "B=2"}, BuildArgs: map[string]string{"V": "1"}}
	run := parse.Instruction{Op: parse.OpRun, Args: "make", Heredocs: []parse.Heredoc{{Name: "EOF", Body: "echo a\n", Expand: true}}}
	ref := stepKey(base, run, "")

	variants := map[string]func() string{
		"parent":    func() string { s := base; s.Parent = "q"; return stepKey(s, run, "") },
		"user":      func() string { s := base; s.User = "root"; return stepKey(s, run, "") },
		"workdir":   func() string { s := base; s.Workdir = "/srv"; return stepKey(s, run, "") },
		"env value": func() string { s := base; s.Env = []string{"A=1", "B=3"}; return stepKey(s, run, "") },
		"build arg": func() string { s := base; s.BuildArgs = map[string]string{"V": "2"}; return stepKey(s, run, "") },
		"command":   func() string { i := run; i.Args = "make all"; return stepKey(base, i, "") },
		"op":        func() string { i := run; i.Op = parse.OpCopy; return stepKey(base, i, "") },
		"heredoc body": func() string {
			i := run
			i.Heredocs = []parse.Heredoc{{Name: "EOF", Body: "echo b\n", Expand: true}}
			return stepKey(base, i, "")
		},
		"sources": func() string { return stepKey(base, run, "other") },
	}
	for name, key := range variants {
		if key() == ref {
			t.Errorf("a different %s gives the same key", name)
		}
	}
}

func TestStepKey_IgnoresEnvOrder(t *testing.T) {
	in := parse.Instruction{Op: parse.OpRun, Args: "make"}
	a := stepKey(stepState{Env: []string{"A=1", "B=2"}}, in, "")
	b := stepKey(stepState{Env: []string{"B=2", "A=1"}}, in, "")
	if a != b {
		t.Error("the order of the environment changes the key")
	}
}

func TestStepKey_KeepsFieldsApart(t *testing.T) {
	in := parse.Instruction{Op: parse.OpRun, Args: "x"}
	if stepKey(stepState{User: "ab", Workdir: "c"}, in, "") == stepKey(stepState{User: "a", Workdir: "bc"}, in, "") {
		t.Error("two states whose fields concatenate alike share a key")
	}
}

func TestBaseStepKey_ChangesWithTheBaseDigestAndThePlatform(t *testing.T) {
	ref := baseStepKey("sha256:aa", "linux/arm64")
	if baseStepKey("sha256:bb", "linux/arm64") == ref {
		t.Error("a new base digest keeps the key")
	}
	if baseStepKey("sha256:aa", "linux/amd64") == ref {
		t.Error("another platform keeps the key")
	}
}

func TestContextSourcesDigest_FollowsContentNotTimestamps(t *testing.T) {
	root := writeTree(t, map[string]string{"src/a.js": "one", "src/b.js": "two"})
	ref := sourcesDigest(t, root, nil, "src")

	old := filepath.Join(root, "src/a.js")
	info, err := os.Stat(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, info.ModTime().Add(-48*3600e9), info.ModTime().Add(-48*3600e9)); err != nil {
		t.Fatal(err)
	}
	if sourcesDigest(t, root, nil, "src") != ref {
		t.Error("a new modification time alone changes the digest")
	}

	if err := os.WriteFile(old, []byte("eno"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if sourcesDigest(t, root, nil, "src") == ref {
		t.Error("new content of the same size and date keeps the digest")
	}
}

func TestContextSourcesDigest_SeesModeRenameAndLinkTarget(t *testing.T) {
	root := writeTree(t, map[string]string{"run.sh": "#!/bin/sh\n", "data/x": "x"})
	if err := os.Symlink("x", filepath.Join(root, "data/link")); err != nil {
		t.Fatal(err)
	}
	ref := sourcesDigest(t, root, nil, ".")

	if err := os.Chmod(filepath.Join(root, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	afterChmod := sourcesDigest(t, root, nil, ".")
	if afterChmod == ref {
		t.Error("a mode change keeps the digest")
	}

	if err := os.Remove(filepath.Join(root, "data/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("y", filepath.Join(root, "data/link")); err != nil {
		t.Fatal(err)
	}
	afterRelink := sourcesDigest(t, root, nil, ".")
	if afterRelink == afterChmod {
		t.Error("a new link target keeps the digest")
	}

	if err := os.Rename(filepath.Join(root, "data/x"), filepath.Join(root, "data/z")); err != nil {
		t.Fatal(err)
	}
	if sourcesDigest(t, root, nil, ".") == afterRelink {
		t.Error("a renamed file keeps the digest")
	}

	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	withDir := sourcesDigest(t, root, nil, ".")
	if err := os.Remove(filepath.Join(root, "empty")); err != nil {
		t.Fatal(err)
	}
	if sourcesDigest(t, root, nil, ".") == withDir {
		t.Error("an empty directory does not count")
	}
}

func TestContextSourcesDigest_LeavesOutWhatDockerignoreExcludes(t *testing.T) {
	root := writeTree(t, map[string]string{"app.js": "app", "node_modules/m/index.js": "m", "debug.log": "l"})
	ig := parse.ParseDockerignore("node_modules\n*.log\n")
	ref := sourcesDigest(t, root, ig, ".")

	if err := os.WriteFile(filepath.Join(root, "node_modules/m/index.js"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "debug.log"), []byte("more"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sourcesDigest(t, root, ig, ".") != ref {
		t.Error("an ignored file changes the digest")
	}
	if sourcesDigest(t, root, nil, ".") == ref {
		t.Error("without .dockerignore the ignored files still stay out")
	}
}

func TestContextSourcesDigest_ExpandsGlobsAndRefusesAMissingSource(t *testing.T) {
	root := writeTree(t, map[string]string{"package.json": "{}", "package-lock.json": "{}"})
	ref := sourcesDigest(t, root, nil, "package*.json")
	if err := os.WriteFile(filepath.Join(root, "package-lock.json"), []byte(`{"v":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if sourcesDigest(t, root, nil, "package*.json") == ref {
		t.Error("a file matched by the glob changed and the digest did not")
	}
	if _, err := contextSourcesDigest(root, []string{"absent.txt"}, nil); err == nil {
		t.Error("a missing source gives a digest")
	}
}

func TestContextSourcesDigest_ReadsThroughALinkedDirectorySource(t *testing.T) {
	root := writeTree(t, map[string]string{"real/f": "one"})
	if err := os.Symlink("real", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	ref := sourcesDigest(t, root, nil, "alias")
	if err := os.WriteFile(filepath.Join(root, "real/f"), []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	if sourcesDigest(t, root, nil, "alias") == ref {
		t.Error("content behind a linked directory source changed and the digest did not")
	}
}
