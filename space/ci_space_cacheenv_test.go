package space

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedCachesLiveOnTheSharedMount(t *testing.T) {
	env := map[string]string{}
	for _, kv := range writableCacheEnv() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for _, k := range []string{"GOMODCACHE", "GOCACHE", "npm_config_cache", "npm_config_store_dir", "pnpm_config_store_dir", "CARGO_HOME"} {
		if !strings.HasPrefix(env[k], "/cache-shared/") {
			t.Errorf("%s=%q: a fresh worktree would start cold", k, env[k])
		}
	}

	shared := t.TempDir()
	if err := ensureSharedCacheDirs(shared); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"GOMODCACHE", "GOCACHE", "npm_config_cache", "npm_config_store_dir", "CARGO_HOME"} {
		dir := filepath.Join(shared, strings.TrimPrefix(env[k], "/cache-shared/"))
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("%s: bind target %s not pre-created: %v", k, dir, err)
		}
	}
}
