//go:build linux

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/lalternativefabrique/sklp/space/ociproc"
	"github.com/lalternativefabrique/sklp/space/pinned"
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
	if err := pinned.Start(cmd); err != nil {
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

// state describes the holder for an error: its exit, or its /proc status.
func (h *stageHolder) state() string {
	if h.exited() {
		return "exited: " + h.cmd.ProcessState.String()
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(h.pid) + "/stat")
	if err != nil {
		return "not reaped, /proc: " + err.Error()
	}
	f := strings.Fields(string(stat))
	if len(f) > 3 {
		comm, _ := os.ReadFile("/proc/" + strconv.Itoa(h.pid) + "/comm")
		return fmt.Sprintf("alive, state %s, ppid %s, comm %s", f[2], f[3], strings.TrimSpace(string(comm)))
	}
	return "alive"
}

// lost reports whether the holder is gone, waiting up to grace for its exit to
// be reaped: a killed holder is a zombie for a moment, setns into it already
// fails with ESRCH while Wait has not returned yet.
func (h *stageHolder) lost(grace time.Duration) bool {
	select {
	case <-h.done:
		return true
	case <-time.After(grace):
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(h.pid) + "/stat")
	if err != nil {
		return true
	}
	if i := strings.LastIndexByte(string(stat), ')'); i >= 0 && i+2 < len(stat) {
		return stat[i+2] == 'Z' || stat[i+2] == 'X'
	}
	return false
}

// mountOverlay mounts lowers (topmost first) under upper at merged.
func (h *stageHolder) mountOverlay(ctx context.Context, lowers []string, upper, work, merged string) error {
	for _, d := range []string{upper, work, merged} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	opts, err := shortOverlayOpts(lowers, upper, work, merged)
	if err != nil {
		return err
	}
	dir := filepath.Dir(merged)
	mount := func(o string) error {
		return h.run(ctx, "sh", "-c", `cd "$1" && shift && exec "$@"`, "sh", dir,
			"mount", "-t", "overlay", "overlay", "-o", o, filepath.Base(merged))
	}
	// A volatile mount leaves this marker and the kernel then refuses the
	// workdir, which a stage mounts again after it kept a layer aside.
	_ = h.run(ctx, "rm", "-rf", filepath.Join(work, "work", "incompat"))
	// Inside a user namespace overlay cannot write its trusted.* xattrs and
	// degrades until dpkg fails with EXDEV/ESTALE; userxattr (5.11+) keeps
	// opaque directories and whiteouts working, as rootless containerd does.
	// Without volatile (5.10+) every file copied up from a lower layer is
	// fsynced on its own: a hardlink farm over an earlier step's files takes
	// minutes. syncLayer makes a kept layer durable instead.
	err = mount(opts + ",userxattr,volatile")
	if err == nil {
		return nil
	}
	if mount(opts+",userxattr") == nil {
		return nil
	}
	if plainErr := mount(opts); plainErr != nil {
		return err
	}
	return nil
}

// syncLayer writes what a volatile overlay left unsynced in dir to disk.
// syncfs on the overlay itself is a no-op when volatile, so it goes to the
// filesystem holding the layer.
func syncLayer(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Syncfs(int(f.Fd()))
}

// shortOverlayOpts names every layer relative to merged's directory, through a
// short symlink beside it when the layer lives elsewhere. libmount's fd-based
// mount hands each option to fsconfig(2), which refuses values over 255 bytes,
// so absolute paths broke every stage with three layers or more.
func shortOverlayOpts(lowers []string, upper, work, merged string) (string, error) {
	dir := filepath.Dir(merged)
	name := filepath.Base(merged)
	short := func(p, link string) (string, error) {
		if filepath.Dir(p) == dir {
			return filepath.Base(p), nil
		}
		at := filepath.Join(dir, link)
		_ = os.Remove(at)
		if err := os.Symlink(p, at); err != nil {
			return "", err
		}
		return link, nil
	}
	rel := make([]string, len(lowers))
	for i, l := range lowers {
		r, err := short(l, lowerLinkName(name, i))
		if err != nil {
			return "", err
		}
		rel[i] = r
	}
	u, err := short(upper, name+".u")
	if err != nil {
		return "", err
	}
	w, err := short(work, name+".w")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("lowerdir=%s,upperdir=%s,workdir=%s", strings.Join(rel, ":"), u, w), nil
}

// lowerLinkName keeps the link of a stacked layer short: lowerdir= is one
// fsconfig value, and every byte of a name is a layer the stack cannot hold.
func lowerLinkName(merged string, i int) string {
	if n, ok := strings.CutPrefix(merged, "stage-"); ok {
		return fmt.Sprintf("l%s.%d", n, i)
	}
	return fmt.Sprintf("%s.l%d", merged, i)
}

const overlayOptionMax = 255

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

// mkdirAll creates p in a stage rootfs. The build's own uid cannot write into
// a directory an image user owns, so that case goes through the mapped root.
func (f stageFS) mkdirAll(p string) error {
	if err := os.MkdirAll(p, 0o755); err == nil || !errors.Is(err, os.ErrPermission) {
		return err
	}
	return f.run("mkdir", "-p", p)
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
