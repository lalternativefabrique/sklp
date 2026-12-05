//go:build linux

package imagebuild

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuild_RunBindMounts(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := t.TempDir()
	os.WriteFile(filepath.Join(ctxDir, "script.sh"), []byte("echo from-script\n"), 0o644)
	os.MkdirAll(filepath.Join(ctxDir, "data"), 0o755)
	os.WriteFile(filepath.Join(ctxDir, "data", "a"), []byte("a\n"), 0o644)

	img, err := buildInContext(t, cache, ctxDir, `FROM `+alpineECR+` AS build
RUN echo built > /out
FROM `+alpineECR+`
RUN --mount=type=bind,source=script.sh,target=/mnt/s.sh sh /mnt/s.sh > /ran
RUN --mount=type=bind,source=data,target=/d cat /d/a > /from-dir && if touch /d/new 2>/dev/null; then echo rw > /ro; else echo ro > /ro; fi
RUN --mount=type=bind,source=data,target=/w/deep,rw touch /w/deep/new && echo ok > /rw
RUN --mount=from=build,source=/out,target=/b cat /b > /from-stage
`)
	if err != nil {
		t.Fatal(err)
	}
	l := img.layer
	for p, want := range map[string]string{
		"/ran":        "from-script\n",
		"/from-dir":   "a\n",
		"/ro":         "ro\n",
		"/rw":         "ok\n",
		"/from-stage": "built\n",
	} {
		if l[p].Sum != sum(want) {
			t.Errorf("%s: want %q, layer has %+v", p, want, l[p])
		}
	}
	for _, p := range []string{"/mnt/s.sh", "/d", "/w", "/w/deep", "/b"} {
		if _, ok := l[p]; ok {
			t.Errorf("mountpoint %s stayed in the image", p)
		}
	}
	if _, ok := l["/mnt"]; !ok {
		t.Error("/mnt belongs to the base image and must stay")
	}
	if _, err := os.Stat(filepath.Join(ctxDir, "data", "new")); err == nil {
		t.Error("a rw bind wrote into the build context")
	}
}
