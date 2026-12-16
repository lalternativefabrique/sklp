package usage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRepoName_WorktreeReportsItsMainRepository(t *testing.T) {
	base := t.TempDir()
	main := filepath.Join(base, "kaiin")
	if err := os.MkdirAll(filepath.Join(main, ".git", "worktrees", "feat-x"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(base, "kaiin-worktrees", "feat-x", "apps", "web")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	gitFile := "gitdir: " + filepath.Join(main, ".git", "worktrees", "feat-x") + "\n"
	if err := os.WriteFile(filepath.Join(base, "kaiin-worktrees", "feat-x", ".git"), []byte(gitFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := RepoName(wt); got != "kaiin" {
		t.Errorf("worktree: got %q, want kaiin", got)
	}
	if got := RepoName(main); got != "kaiin" {
		t.Errorf("main checkout: got %q, want kaiin", got)
	}
}

func TestRecord_KeepsEveryRepository(t *testing.T) {
	side := filepath.Join(t.TempDir(), "x.users")
	for _, name := range []string{"kaiin", "tornad", "kaiin"} {
		mu.Lock()
		owner = name
		mu.Unlock()
		Record(side)
	}
	if got := Read(side); len(got) != 2 {
		t.Errorf("want kaiin and tornad, got %v", got)
	}
	mu.Lock()
	owner = "workspace"
	mu.Unlock()
	SetOwnerFromDir(filepath.Join(t.TempDir(), "workspace"))
	if Owner() != "" {
		t.Errorf("a dir outside git must record nothing, got %q", Owner())
	}
}
