//go:build linux

package imagebuild

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStageHolder_OverlayIsVolatileAndMountsAgainOnTheSameWorkdir(t *testing.T) {
	h := startTestHolder(t)
	work := t.TempDir()
	removeInUserns(t, h, work)
	ctx := context.Background()
	base := filepath.Join(work, "base")
	for i := 0; i < 200; i++ {
		p := filepath.Join(base, "store", fmt.Sprintf("f%d", i))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	upper, wd, merged := filepath.Join(work, "upper"), filepath.Join(work, "wd"), filepath.Join(work, "merged")
	if err := h.mountOverlay(ctx, []string{base}, upper, wd, merged); err != nil {
		t.Fatalf("mount: %v", err)
	}
	mounts, err := os.ReadFile(fmt.Sprintf("/proc/%d/mounts", h.pid))
	if err != nil {
		t.Fatal(err)
	}
	volatile := false
	for _, line := range strings.Split(string(mounts), "\n") {
		if strings.Contains(line, " "+merged+" overlay ") && strings.Contains(line, "volatile") {
			volatile = true
		}
	}
	if !volatile {
		t.Skipf("this kernel mounted the overlay without volatile:\n%s", mounts)
	}

	if err := h.run(ctx, "cp", "-al", filepath.Join(merged, "store"), filepath.Join(merged, "prod")); err != nil {
		t.Fatalf("hardlinks over the lower layer: %v", err)
	}
	if err := h.run(ctx, "umount", merged); err != nil {
		t.Fatal(err)
	}
	if err := syncLayer(upper); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(upper, "prod")); len(entries) != 200 {
		t.Fatalf("the upper holds %d linked files, want 200", len(entries))
	}
	if err := h.mountOverlay(ctx, []string{base}, upper, wd, merged); err != nil {
		t.Fatalf("second mount on the workdir a volatile mount used: %v", err)
	}
}

const linkedStoreDockerfile = `FROM ` + alpineECR + `
RUN mkdir /store && for i in $(seq 300); do echo $i > /store/$i; done
COPY note.txt /note.txt
RUN cp -al /store /prod && cat /prod/300 > /last
`

func TestBuild_StepCacheKeepsHardlinksOverAnEarlierStep(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := stampedContext(t)
	first, _ := buildWithStepCache(t, cache, ctxDir, linkedStoreDockerfile, true)
	if first["/prod/300"].Sum == "" || first["/prod/300"].Sum != first["/store/300"].Sum {
		t.Fatalf("/prod/300 = %+v, /store/300 = %+v", first["/prod/300"], first["/store/300"])
	}
	again, progress := buildWithStepCache(t, cache, ctxDir, linkedStoreDockerfile, true)
	if n := strings.Count(progress, "CACHED"); n != 3 {
		t.Errorf("%d units reused, want 3:\n%s", n, progress)
	}
	if d := layerDifferences(first, again); d != "" {
		t.Errorf("the image built from kept layers differs:\n%s", d)
	}
}
