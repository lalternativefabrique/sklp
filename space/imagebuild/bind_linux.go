//go:build linux

package imagebuild

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
	"github.com/lalternativefabrique/sklp/space"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

type runBinds struct {
	fs          stageFS
	mounts      []runnerbuild.CacheMount
	mountpoints []string
	scratch     string
}

// bindMounts resolves RUN --mount=type=bind requests. A read-only bind mounts
// the source itself; a read-write one mounts a copy, so the RUN never changes
// the build context or another stage.
func (o Options) bindMounts(ctx context.Context, df *parse.Dockerfile, stageRootfs []string, rootfs, workdir string, binds []parse.BindMount) (*runBinds, error) {
	rb := &runBinds{fs: o.fs}
	for i, b := range binds {
		root := o.ContextDir
		if b.From != "" {
			src, ok := stageRootfsByRef(df, stageRootfs, b.From)
			switch {
			case ok:
			case namesStage(df, b.From):
				return rb, fmt.Errorf("RUN --mount from=%q: stage not built", b.From)
			default:
				o.progressf("  pulling %s for RUN --mount", b.From)
				var err error
				if src, _, err = space.PrepareImageWithConfigFor(ctx, o.cacheRoot, b.From, o.Platform.Arch); err != nil {
					return rb, fmt.Errorf("RUN --mount from=%q: pull image: %w", b.From, err)
				}
			}
			root = src
		}
		src := filepath.Join(root, filepath.Clean("/"+b.Source))
		if _, err := os.Stat(src); err != nil {
			return rb, fmt.Errorf("RUN --mount=type=bind source %q: %w", b.Source, err)
		}
		target := b.Target
		if !strings.HasPrefix(target, "/") {
			target = filepath.Join(workdir, target)
		}
		target = filepath.Clean(target)
		if b.ReadWrite {
			if rb.scratch == "" {
				var err error
				if rb.scratch, err = os.MkdirTemp(o.cacheRoot, "sklp-bind-"); err != nil {
					return rb, err
				}
			}
			cp := filepath.Join(rb.scratch, fmt.Sprint(i))
			if err := o.fs.cpA(src, cp); err != nil {
				return rb, fmt.Errorf("RUN --mount=type=bind,rw source %q: %w", b.Source, err)
			}
			src = cp
		}
		rb.mountpoints = append(rb.mountpoints, missingFrom(rootfs, target)...)
		rb.mounts = append(rb.mounts, runnerbuild.CacheMount{Source: src, Target: target, ReadOnly: !b.ReadWrite})
	}
	return rb, nil
}

// missingFrom lists target and the parents of it that rootfs lacks, deepest
// first: the mountpoints the runtime creates and the image must not keep.
func missingFrom(rootfs, target string) []string {
	var out []string
	for p := target; p != "/"; p = filepath.Dir(p) {
		if _, err := os.Lstat(filepath.Join(rootfs, p)); err == nil {
			break
		}
		out = append(out, filepath.Join(rootfs, p))
	}
	return out
}

// release drops the mountpoints the RUN left behind, when still empty, and
// the read-write copies.
func (rb *runBinds) release() {
	for _, p := range rb.mountpoints {
		if fi, err := os.Lstat(p); err == nil && (fi.IsDir() || fi.Size() == 0) {
			_ = rb.fs.run("rmdir", "--ignore-fail-on-non-empty", p)
			if !fi.IsDir() {
				_ = rb.fs.run("rm", "-f", p)
			}
		}
	}
	if rb.scratch != "" {
		_ = rb.fs.run("rm", "-rf", rb.scratch)
		_ = os.RemoveAll(rb.scratch)
	}
}
