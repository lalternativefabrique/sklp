package embed

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExtractWritesExecutable(t *testing.T) {
	cache := t.TempDir()
	content := []byte("#!/bin/sh\necho hi\n")

	path, err := extract(cache, "runc", sumHex(content), content)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	want := filepath.Join(cache, "runtime", "bin", "runc")
	if path != want {
		t.Fatalf("path = %q, want %q", path, want)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("extracted file is not executable: mode %v", info.Mode())
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("content mismatch: got %q", got)
	}
}

func TestExtractIdempotentDoesNotRewrite(t *testing.T) {
	cache := t.TempDir()
	content := []byte("binary-bytes")

	path, err := extract(cache, "slirp4netns", sumHex(content), content)
	if err != nil {
		t.Fatalf("first extract: %v", err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}

	// Same content → must not rewrite (mtime preserved).
	path2, err := extract(cache, "slirp4netns", sumHex(content), content)
	if err != nil {
		t.Fatalf("second extract: %v", err)
	}
	if path2 != path {
		t.Fatalf("path changed: %q vs %q", path2, path)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("file was rewritten: mtime %v -> %v", before.ModTime(), after.ModTime())
	}
}

func TestExtractRewritesStaleContent(t *testing.T) {
	cache := t.TempDir()

	oldContent := []byte("old-version")
	path, err := extract(cache, "runc", sumHex(oldContent), oldContent)
	if err != nil {
		t.Fatalf("extract old: %v", err)
	}

	newContent := []byte("new-version-after-sklp-upgrade")
	if _, err := extract(cache, "runc", sumHex(newContent), newContent); err != nil {
		t.Fatalf("extract new: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(newContent) {
		t.Fatalf("stale content not rewritten: got %q", got)
	}
	if sumHex(got) != sumHex(newContent) {
		t.Fatalf("hash mismatch after rewrite")
	}
}

func TestExtractRejectsEmpty(t *testing.T) {
	cache := t.TempDir()
	_, err := extract(cache, "runc", sumHex(nil), nil)
	if err == nil {
		t.Fatal("expected error for empty embedded binary, got nil")
	}
}

func TestExtractRejectsUnexpectedHash(t *testing.T) {
	cache := t.TempDir()
	_, err := extract(cache, "runc", sumHex([]byte("expected")), []byte("tampered"))
	if err == nil {
		t.Fatal("expected hash mismatch for tampered embedded binary")
	}
}

func TestExtractTrustsStampWithoutReadingBinary(t *testing.T) {
	cache := t.TempDir()
	content := []byte("runc-bytes")
	path, err := extract(cache, "runc", sumHex(content), content)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if err := os.Chmod(path, 0o111); err != nil {
		t.Fatal(err)
	}
	if _, err := extract(cache, "runc", sumHex(content), content); err != nil {
		t.Fatalf("second extract: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o111 {
		t.Fatalf("binary was read or rewritten despite a matching stamp: mode %v", info.Mode().Perm())
	}
}

func TestExtractRewritesBinaryChangedBehindStamp(t *testing.T) {
	cache := t.TempDir()
	content := []byte("runc-bytes")
	path, err := extract(cache, "runc", sumHex(content), content)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if err := os.WriteFile(path, []byte("tampered!!"), 0o755); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := extract(cache, "runc", sumHex(content), content); err != nil {
		t.Fatalf("second extract: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("changed binary not restored: got %q", got)
	}
}

func TestExtractRewritesStamplessMismatch(t *testing.T) {
	cache := t.TempDir()
	content := []byte("runc-bytes")
	dir := filepath.Join(cache, "runtime", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "runc")
	if err := os.WriteFile(path, []byte("other"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := extract(cache, "runc", sumHex(content), content); err != nil {
		t.Fatalf("extract: %v", err)
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(content) {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(path + ".sha256"); err != nil {
		t.Fatalf("stamp not written: %v", err)
	}
}
