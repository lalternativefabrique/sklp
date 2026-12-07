//go:build linux

package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceCommitTimeIsHeadCommitTime(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
			"GIT_COMMITTER_DATE=2024-03-01T10:00:00Z", "GIT_AUTHOR_DATE=2024-03-01T10:00:00Z")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	ctxDir := filepath.Join(repo, "app")
	if err := os.MkdirAll(ctxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-q", "-m", "init")

	t.Setenv("SOURCE_DATE_EPOCH", "")
	want := time.Date(2024, 3, 1, 10, 0, 0, 0, time.UTC)
	if got := sourceCommitTime(ctxDir); !got.Equal(want) {
		t.Errorf("sourceCommitTime = %v, want %v", got, want)
	}

	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	if got := sourceCommitTime(ctxDir); !got.IsZero() {
		t.Errorf("a caller-set SOURCE_DATE_EPOCH must win, got %v", got)
	}
}

func TestSourceCommitTimeOutsideARepoIsZero(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "")
	if got := sourceCommitTime(t.TempDir()); !got.IsZero() {
		t.Errorf("got %v, want zero", got)
	}
}
