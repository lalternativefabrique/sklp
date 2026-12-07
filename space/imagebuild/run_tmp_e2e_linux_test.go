//go:build linux

package imagebuild

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuild_RunSeesWhatCopyPutInTmp(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(ctxDir, "pin.txt"), []byte("v1.2.3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	img, err := buildInContext(t, cache, ctxDir, `FROM `+alpineECR+`
COPY pin.txt /tmp/pin.txt
RUN cp /tmp/pin.txt /pinned && echo left > /tmp/left-by-run
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.layer["/pinned"].Size; got != 7 {
		t.Errorf("/pinned is %d bytes, want the 7 of the file COPY put in /tmp", got)
	}
	if img.layer["/tmp/pin.txt"].Size != 7 {
		t.Errorf("the image lost /tmp/pin.txt: %+v", img.layer["/tmp/pin.txt"])
	}
	if img.layer["/tmp/left-by-run"].Size != 5 {
		t.Errorf("what RUN left in /tmp is not in the image, unlike a Docker build: %+v", img.layer["/tmp/left-by-run"])
	}
}
