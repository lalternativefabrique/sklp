package embed

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// binDir is the subdirectory under cacheRoot where extracted helper binaries
// live. Kept here (untagged) so callers and tests share one definition.
func binDir(cacheRoot string) string {
	return filepath.Join(cacheRoot, "runtime", "bin")
}

// extract writes content to <cacheRoot>/runtime/bin/<name> with mode 0755 and
// returns its path. A file already on disk is trusted without being read again
// while it keeps the size and mtime recorded in its <name>.sha256 stamp, so a
// command that execs runc repeatedly reads the binary at most once.
func extract(cacheRoot, name, wantSHA256 string, content []byte) (string, error) {
	if len(content) == 0 {
		return "", fmt.Errorf("embedded binary %q is empty: build was not run with the helper binaries present (run `go generate ./space/embed/`)", name)
	}
	if err := verifyEmbedded(name, wantSHA256, content); err != nil {
		return "", err
	}
	dir := binDir(cacheRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)

	if fi, err := os.Stat(path); err == nil && stampMatches(path, wantSHA256, fi) {
		return path, nil
	}
	if existing, err := os.ReadFile(path); err == nil && sumHex(existing) == wantSHA256 {
		_ = os.Chmod(path, 0o755)
		writeStamp(path, wantSHA256)
		return path, nil
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, content, 0o755); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}
	writeStamp(path, wantSHA256)
	return path, nil
}

var verifiedEmbedded sync.Map

func verifyEmbedded(name, wantSHA256 string, content []byte) error {
	if _, ok := verifiedEmbedded.Load(name + "@" + wantSHA256); ok {
		return nil
	}
	got := sumHex(content)
	if subtle.ConstantTimeCompare([]byte(got), []byte(wantSHA256)) != 1 {
		return fmt.Errorf("embedded binary %q sha256 mismatch: got %s want %s (rerun `go generate ./space/embed/`)", name, got, wantSHA256)
	}
	verifiedEmbedded.Store(name+"@"+wantSHA256, true)
	return nil
}

func stampPath(path string) string { return path + ".sha256" }

func stampLine(sha string, fi os.FileInfo) string {
	return sha + " " + strconv.FormatInt(fi.Size(), 10) + " " + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
}

func stampMatches(path, wantSHA256 string, fi os.FileInfo) bool {
	b, err := os.ReadFile(stampPath(path))
	return err == nil && strings.TrimSpace(string(b)) == stampLine(wantSHA256, fi)
}

func writeStamp(path, sha string) {
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	tmp := stampPath(path) + ".tmp"
	if os.WriteFile(tmp, []byte(stampLine(sha, fi)+"\n"), 0o644) != nil {
		os.Remove(tmp)
		return
	}
	if os.Rename(tmp, stampPath(path)) != nil {
		os.Remove(tmp)
	}
}

func sumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
