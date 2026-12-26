// Package usage records which repository used a cached image or runner.
package usage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	mu    sync.Mutex
	owner string
)

// SetOwnerFromDir names the repository the current process works for, read
// from the git checkout holding dir. A CI checkout mounted at /workspace names
// no repository and records nothing.
func SetOwnerFromDir(dir string) {
	name := RepoName(dir)
	if name == "workspace" {
		name = ""
	}
	mu.Lock()
	owner = name
	mu.Unlock()
}

// Owner is the repository recorded against what this process uses.
func Owner() string {
	mu.Lock()
	defer mu.Unlock()
	return owner
}

// RepoName returns the main repository name of the git checkout holding dir,
// so every worktree of a repository reports the same name. Empty outside git.
func RepoName(dir string) string {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		gitPath := filepath.Join(dir, ".git")
		info, err := os.Stat(gitPath)
		if err == nil {
			if info.IsDir() {
				return filepath.Base(dir)
			}
			return worktreeRepo(gitPath, dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func worktreeRepo(gitFile, dir string) string {
	b, err := os.ReadFile(gitFile)
	if err != nil {
		return filepath.Base(dir)
	}
	gitdir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(b)), "gitdir:"))
	if i := strings.Index(gitdir, string(filepath.Separator)+".git"+string(filepath.Separator)+"worktrees"+string(filepath.Separator)); i > 0 {
		return filepath.Base(gitdir[:i])
	}
	return filepath.Base(dir)
}

// Record stamps the current owner as a user of the sidecar file at path.
// Best-effort: a failed write only loses the attribution.
func Record(path string) {
	name := Owner()
	if name == "" {
		return
	}
	users := Read(path)
	users[name] = time.Now().UTC()
	blob, err := json.Marshal(users)
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if os.WriteFile(tmp, blob, 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}

// Read returns the repositories recorded in the sidecar at path, with the last
// time each one used it.
func Read(path string) map[string]time.Time {
	out := map[string]time.Time{}
	blob, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(blob, &out)
	return out
}
