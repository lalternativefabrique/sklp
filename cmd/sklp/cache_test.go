package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCacheStatus_RemoteDisabled(t *testing.T) {
	t.Setenv("SKLP_REMOTE_CACHE_URL", "")
	t.Setenv("SKLP_REMOTE_CACHE_BUCKET", "")
	repo := t.TempDir()
	// Plant a fake local cache file so the size walker has something
	// to report.
	cacheDir := filepath.Join(repo, ".sklp", "cache", "runs", "abc")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "result.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := writeCacheStatus(context.Background(), &out, repo); err != nil {
		t.Fatalf("writeCacheStatus: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "local cache:") {
		t.Errorf("missing local section: %s", got)
	}
	if !strings.Contains(got, "remote cache: disabled") {
		t.Errorf("missing remote disabled line: %s", got)
	}
	if !strings.Contains(got, "(none)") {
		t.Errorf("missing last upload line: %s", got)
	}
}

func TestCacheStatus_RemoteEnabled(t *testing.T) {
	t.Setenv("SKLP_REMOTE_CACHE_URL", "https://s3.fr-par.scw.cloud")
	t.Setenv("SKLP_REMOTE_CACHE_BUCKET", "my-bucket")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIA")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv("AWS_REGION", "fr-par")

	repo := t.TempDir()
	var out bytes.Buffer
	if err := writeCacheStatus(context.Background(), &out, repo); err != nil {
		t.Fatalf("writeCacheStatus: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "https://s3.fr-par.scw.cloud") || !strings.Contains(got, "my-bucket") {
		t.Errorf("expected endpoint + bucket in output, got: %s", got)
	}
}

func TestHumanBytes(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{2048, "2.00 KiB"},
	}
	for _, c := range cases {
		if got := humanBytes(c.in); got != c.want {
			t.Errorf("humanBytes(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}
