//go:build linux

package imagebuild

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lalternativefabrique/sklp/space/ociproc"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

// stageHolder parks a process in its own user and mount namespaces so the
// build's stage overlays have somewhere to be mounted: a rootless overlay only
// exists in a mount namespace its user namespace owns. The host reaches a
// mounted stage through /proc/<pid>/root; cp, tar and runc enter the holder.
type stageHolder struct {
	cmd  *exec.Cmd
	pid  int
	done chan struct{}
}

func startStageHolder(ctx context.Context) (*stageHolder, error) {
	ident, err := ociproc.ResolveIdentity(os.Getuid(), os.Getgid())
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "unshare", holderArgs(ident)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start stage holder: %w", err)
	}
	h := &stageHolder{cmd: cmd, pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(h.done)
	}()
	deadline := time.After(10 * time.Second)
	for {
		comm, _ := os.ReadFile("/proc/" + strconv.Itoa(h.pid) + "/comm")
		if strings.TrimSpace(string(comm)) == "sleep" {
			return h, nil
		}
		select {
		case <-h.done:
			return nil, fmt.Errorf("stage holder exited: %s", strings.TrimSpace(stderr.String()))
		case <-deadline:
			h.close()
			return nil, fmt.Errorf("stage holder not ready after 10s: %s", strings.TrimSpace(stderr.String()))
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// holderArgs maps the holder like a RUN step's container: the caller as root,
// the delegated subuid range from 1. The sleep has to be exec'd inside the
// namespaces, not forked from a process that unshared, for the host to be
// allowed through /proc/<pid>/root.
func holderArgs(ident ociproc.Identity) []string {
	args := []string{"--user", "--map-root-user"}
	if ident.UIDCount > 0 && ident.GIDCount > 0 {
		args = append(args,
			fmt.Sprintf("--map-users=1:%d:%d", ident.UIDBase, ident.UIDCount),
			fmt.Sprintf("--map-groups=1:%d:%d", ident.GIDBase, ident.GIDCount))
	}
	return append(args, "--mount", "--propagation", "private", "sleep", "infinity")
}

// view is where the host sees path as the holder does, overlays included.
func (h *stageHolder) view(path string) string {
	return "/proc/" + strconv.Itoa(h.pid) + "/root" + path
}

func (h *stageHolder) command(ctx context.Context, argv ...string) *exec.Cmd {
	args := append(ociproc.EnterArgs(h.pid, true), "--")
	return exec.CommandContext(ctx, "nsenter", append(args, argv...)...)
}

func (h *stageHolder) run(ctx context.Context, argv ...string) error {
	out, err := h.command(ctx, argv...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s%s", argv[0], err, strings.TrimSpace(string(out)), h.exitNote())
	}
	return nil
}

func (h *stageHolder) exitNote() string {
	if !h.exited() {
		return ""
	}
	return fmt.Sprintf(" (stage holder %d exited: %s)", h.pid, h.cmd.ProcessState)
}

func (h *stageHolder) exited() bool {
	select {
	case <-h.done:
		return true
	default:
		return false
	}
}

// mountOverlay mounts lowers (topmost first) under upper at merged.
func (h *stageHolder) mountOverlay(ctx context.Context, lowers []string, upper, work, merged string) error {
	for _, d := range []string{upper, work, merged} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	opts := fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", strings.Join(lowers, ":"), upper, work)
	// Inside a user namespace overlay cannot write its trusted.* xattrs and
	// degrades until dpkg fails with EXDEV/ESTALE; userxattr (5.11+) keeps
	// opaque directories and whiteouts working, as rootless containerd does.
	err := h.run(ctx, "mount", "-t", "overlay", "overlay", "-o", opts+",userxattr", merged)
	if err == nil {
		return nil
	}
	if plainErr := h.run(ctx, "mount", "-t", "overlay", "overlay", "-o", opts, merged); plainErr != nil {
		return err
	}
	return nil
}

// close kills the holder and waits for it; its mount namespace, and every
// overlay in it, goes with it.
func (h *stageHolder) close() {
	if h == nil {
		return
	}
	_ = h.cmd.Process.Kill()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
	}
}

// openStageHolder starts the holder when the step runner can follow it into
// its namespaces. Nested in a user namespace already (a Space CI runner), or
// when the holder cannot start, the build copies every stage instead, as
// BuildKit's native snapshotter and containers/storage's vfs driver do.
func openStageHolder(ctx context.Context, steps runnerbuild.StepRunner, opts Options) (*stageHolder, runnerbuild.StepRunner) {
	enterable, ok := steps.(interface {
		InNamespaceOf(pid int) runnerbuild.StepRunner
	})
	if !ok || runnerbuild.NestedUserns() {
		return nil, steps
	}
	h, err := startStageHolder(ctx)
	if err != nil {
		opts.progressf("overlay unavailable, stages are copied: %v", err)
		return nil, steps
	}
	return h, enterable.InNamespaceOf(h.pid)
}

// stageFS reaches stage rootfs either directly or through the holder.
type stageFS struct {
	holder *stageHolder
}

func (f stageFS) cpA(args ...string) error {
	if f.holder == nil {
		return cpA(args...)
	}
	return f.holder.run(context.Background(), append([]string{"cp", "-a"}, args...)...)
}

// run executes argv against stage rootfs as the build's mapped root.
func (f stageFS) run(argv ...string) error {
	if f.holder != nil {
		return f.holder.run(context.Background(), argv...)
	}
	full := usernsArgv(runnerbuild.NestedUserns(), os.Getuid(), argv)
	out, err := exec.Command(full[0], full[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", argv[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// copyTree copies a whole rootfs, owners and device nodes included.
func (f stageFS) copyTree(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return f.cpA(src+"/.", dst)
}

// materializeStage gives a stage a writable rootfs at raw over lowers (topmost
// first), and returns the path the build works on plus the lowers a
// `FROM <this stage>` stacks on. src is what a copy reads when no overlay can
// be mounted.
func (o Options) materializeStage(ctx context.Context, raw, src string, lowers []string) (string, []string, error) {
	h := o.fs.holder
	if h != nil {
		upper := raw + ".upper"
		err := o.timed("mount overlay", func() error {
			return h.mountOverlay(ctx, lowers, upper, raw+".work", raw)
		})
		if err == nil {
			return h.view(raw), append([]string{upper}, lowers...), nil
		}
		o.progressf("  overlay mount failed, copying the rootfs: %v", err)
	}
	o.progressf("  copying base rootfs (this can take a moment for a large base)")
	if err := o.timed("copy base rootfs", func() error { return o.fs.copyTree(src, raw) }); err != nil {
		return "", nil, err
	}
	if h != nil {
		return h.view(raw), []string{raw}, nil
	}
	return raw, []string{raw}, nil
}
