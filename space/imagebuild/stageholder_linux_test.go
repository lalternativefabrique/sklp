//go:build linux

package imagebuild

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/lalternativefabrique/sklp/internal/integtest"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

func startTestHolder(t *testing.T) *stageHolder {
	t.Helper()
	integtest.SkipUnlessRootlessBuild(t)
	if runnerbuild.NestedUserns() {
		t.Skip("already in a user namespace: the build copies stages there")
	}
	h, err := startStageHolder(context.Background())
	if err != nil {
		integtest.Demand(t, err.Error())
		t.Skipf("stage holder unavailable: %v", err)
	}
	t.Cleanup(h.close)
	return h
}

// removeInUserns closes the holder, then removes dir as the mapped root:
// overlay leaves a 000 work/work behind that the host uid cannot delete.
func removeInUserns(t *testing.T, h *stageHolder, dir string) {
	t.Helper()
	t.Cleanup(func() {
		h.close()
		out, err := exec.Command("unshare", "--user", "--map-root-user",
			"--map-users=1:100000:65535", "--map-groups=1:100000:65535",
			"rm", "-rf", dir).CombinedOutput()
		if err != nil {
			t.Errorf("remove %s: %v: %s", dir, err, out)
		}
	})
}

func tarNames(t *testing.T, h *stageHolder, rootfs string) []string {
	t.Helper()
	var buf bytes.Buffer
	if err := tarRootfsInUserns(context.Background(), h, rootfs, &buf); err != nil {
		t.Fatalf("tar: %v", err)
	}
	var names []string
	tr := tar.NewReader(&buf)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, strings.TrimSuffix(strings.TrimPrefix(hdr.Name, "./"), "/"))
	}
	sort.Strings(names)
	return names
}

func TestStageHolder_OverlayLeavesTheBaseUntouched(t *testing.T) {
	h := startTestHolder(t)
	work := t.TempDir()
	removeInUserns(t, h, work)
	base := filepath.Join(work, "base")
	if err := os.MkdirAll(filepath.Join(base, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "etc", "os-release"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := Options{fs: stageFS{holder: h}}
	raw := filepath.Join(work, "stage-0")
	rootfs, lowers, err := opts.materializeStage(context.Background(), raw, base, []string{base})
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if rootfs != h.view(raw) {
		t.Fatalf("rootfs = %q, want the holder view of %q", rootfs, raw)
	}
	if len(lowers) != 2 || lowers[0] != raw+".upper" || lowers[1] != base {
		t.Fatalf("lowers = %v", lowers)
	}

	if err := os.MkdirAll(filepath.Join(rootfs, "app"), 0o755); err != nil {
		t.Fatalf("host write through the view: %v", err)
	}
	if err := opts.fs.cpA(filepath.Join(base, "etc", "os-release"), filepath.Join(rootfs, "app", "copied")); err != nil {
		t.Fatalf("cp through the holder: %v", err)
	}
	if err := h.run(context.Background(), "rm", filepath.Join(rootfs, "etc", "os-release")); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(base, "etc", "os-release")); err != nil {
		t.Errorf("a delete in the stage reached the base: %v", err)
	}
	if entries, _ := os.ReadDir(raw); len(entries) != 0 {
		t.Errorf("the host-side mountpoint must stay empty, has %d entries", len(entries))
	}
	got := strings.Join(tarNames(t, h, rootfs), " ")
	if got != " app app/copied etc" {
		t.Errorf("tar of the stage = %q", got)
	}
}

func TestStageHolder_FromStageStacksOnTheParentUpper(t *testing.T) {
	h := startTestHolder(t)
	work := t.TempDir()
	removeInUserns(t, h, work)
	base := filepath.Join(work, "base")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "from-base"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	opts := Options{fs: stageFS{holder: h}}

	parent, parentLowers, err := opts.materializeStage(context.Background(), filepath.Join(work, "stage-0"), base, []string{base})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parent, "from-parent"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	child, _, err := opts.materializeStage(context.Background(), filepath.Join(work, "stage-1"), parent, parentLowers)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(child, "from-child"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(tarNames(t, h, child), " "); got != " from-base from-child from-parent" {
		t.Errorf("child stage = %q", got)
	}
	if got := strings.Join(tarNames(t, h, parent), " "); got != " from-base from-parent" {
		t.Errorf("a child write reached its parent stage: %q", got)
	}
}

func TestStageHolder_CopyRootfsToOutlivesClose(t *testing.T) {
	h := startTestHolder(t)
	work := t.TempDir()
	removeInUserns(t, h, work)
	base := filepath.Join(work, "base")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	opts := Options{fs: stageFS{holder: h}}
	rootfs, _, err := opts.materializeStage(context.Background(), filepath.Join(work, "stage-0"), base, []string{base})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootfs, "built"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := Result{Rootfs: rootfs, holder: h}
	dst := filepath.Join(work, "plain")
	if err := res.CopyRootfsTo(dst); err != nil {
		t.Fatal(err)
	}
	res.Close()
	if b, err := os.ReadFile(filepath.Join(dst, "built")); err != nil || string(b) != "ok" {
		t.Errorf("copied rootfs after Close: %q, %v", b, err)
	}
}

func TestStageHolder_DiesWithTheBuildContext(t *testing.T) {
	integtest.SkipUnlessRootlessBuild(t)
	if runnerbuild.NestedUserns() {
		t.Skip("already in a user namespace")
	}
	ctx, cancel := context.WithCancel(context.Background())
	h, err := startStageHolder(ctx)
	if err != nil {
		integtest.Demand(t, err.Error())
		t.Skipf("stage holder unavailable: %v", err)
	}
	cancel()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		h.close()
		t.Fatal("holder still alive 5s after the build context was cancelled")
	}
}

func TestOpenStageHolder_SkipsARunnerThatCannotFollow(t *testing.T) {
	steps := runnerbuild.UnshareStepRunner{}
	h, got := openStageHolder(context.Background(), steps, Options{})
	if h != nil {
		h.close()
		t.Fatal("a runner without InNamespaceOf must keep the copy path")
	}
	if _, ok := got.(runnerbuild.UnshareStepRunner); !ok {
		t.Errorf("runner replaced: %T", got)
	}
}

func TestShortOverlayOpts_StaysUnderTheFsconfigLimit(t *testing.T) {
	dir := t.TempDir()
	stages := filepath.Join(dir, "work", "build-0123456789abcdef0123456789abcdef", "stages")
	if err := os.MkdirAll(stages, 0o755); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, "rootfs", strings.Repeat("c", 64))
	lowers := []string{base}
	for i := 0; i < 12; i++ {
		lowers = append([]string{filepath.Join(stages, fmt.Sprintf("stage-%d.upper", i))}, lowers...)
	}
	merged := filepath.Join(stages, "stage-12")
	opts, err := shortOverlayOpts(lowers, merged+".upper", merged+".work", merged)
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range strings.Split(opts, ",") {
		if len(kv) > 255 {
			t.Errorf("fsconfig refuses values over 255 bytes, got %d: %s", len(kv), kv)
		}
	}
	if !strings.Contains(opts, "upperdir=stage-12.upper,") || !strings.HasPrefix(opts, "lowerdir=stage-11.upper:") {
		t.Errorf("sibling layers must be named by their base name: %s", opts)
	}
	if got, err := os.Readlink(filepath.Join(stages, "stage-12.l12")); err != nil || got != base {
		t.Errorf("a layer outside the stages dir is reached through a symlink, got %q %v", got, err)
	}
}
