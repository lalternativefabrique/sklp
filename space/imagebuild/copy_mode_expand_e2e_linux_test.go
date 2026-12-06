//go:build linux

package imagebuild

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuild_DockerignoreCopyKeepsDirModeAndRunKeepsShellDefaults(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := t.TempDir()
	os.WriteFile(filepath.Join(ctxDir, ".dockerignore"), []byte("src/skip.txt\n"), 0o644)
	os.MkdirAll(filepath.Join(ctxDir, "src", "lib"), 0o755)
	os.Chmod(filepath.Join(ctxDir, "src"), 0o755)
	os.WriteFile(filepath.Join(ctxDir, "src", "index.ts"), []byte("x\n"), 0o644)
	os.WriteFile(filepath.Join(ctxDir, "src", "skip.txt"), []byte("no\n"), 0o644)
	os.WriteFile(filepath.Join(ctxDir, "src", "lib", "ro.txt"), []byte("ro\n"), 0o644)
	os.Chmod(filepath.Join(ctxDir, "src", "lib"), 0o555)
	t.Cleanup(func() { os.Chmod(filepath.Join(ctxDir, "src", "lib"), 0o755) })

	img, err := buildInContext(t, cache, ctxDir, `FROM `+alpineECR+`
ARG VERSION=1.2
WORKDIR /app
COPY src ./src
RUN f=shell; echo "${f:-none} ${VERSION:-0} ${unset:+alt}" > /exp
`)
	if err != nil {
		t.Fatal(err)
	}
	l := img.layer
	if got := l["/app/src"].Mode & 0o777; got != 0o755 {
		t.Errorf("/app/src mode %o, want 755 like the context dir", got)
	}
	if got := l["/app/src/lib"].Mode & 0o777; got != 0o555 {
		t.Errorf("/app/src/lib mode %o, want 555 like the context dir", got)
	}
	if l["/app/src/lib/ro.txt"].Sum != sum("ro\n") {
		t.Error("file under a read-only dir was not copied")
	}
	if _, ok := l["/app/src/skip.txt"]; ok {
		t.Error(".dockerignore'd file was copied")
	}
	if l["/exp"].Sum != sum("shell 1.2 \n") {
		t.Errorf("/exp: shell defaults were expanded at parse time: %+v", l["/exp"])
	}
}
