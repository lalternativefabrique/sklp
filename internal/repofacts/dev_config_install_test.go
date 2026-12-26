package repofacts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevConfigInstallsNodeDependenciesBeforeTheApp(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"package.json":      `{"name":"app","scripts":{"dev":"vite"},"devDependencies":{"vite":"^8.0.0"}}`,
		"package-lock.json": `{"lockfileVersion":3}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	yaml, _ := DevConfig(root)
	install := strings.Index(yaml, "  install:\n    run: npm install --no-audit --no-fund\n    workdir: .\n    oneshot: true\n")
	if install < 0 {
		t.Fatalf("no npm install oneshot:\n%s", yaml)
	}
	if !strings.Contains(yaml[install:], "depends_on:\n      - install\n") {
		t.Fatalf("the app does not wait for the install:\n%s", yaml)
	}
}
