package runnerbuild

import (
	"bufio"
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const stepPlanEnv = "SKLP_BUILD_STEP_PLAN"

// stepPlan is what the driver reads inside the step container. Env is the
// environment every step starts from; HomeFromUser means no one set HOME, so a
// step run as a user gets that user's home directory, as with Docker. RootEnv
// points the toolchains at the standard caches under /root: only a root step
// gets it, any other user keeps the defaults its own HOME gives. Owners are
// applied, as root, before the first step.
type stepPlan struct {
	Env          []string         `json:"env"`
	RootEnv      []string         `json:"root_env,omitempty"`
	HomeFromUser bool             `json:"home_from_user,omitempty"`
	Owners       []mountOwnership `json:"owners,omitempty"`
	Steps        []Step           `json:"steps"`
	ExitFile     string           `json:"exit_file"`
	Debug        bool             `json:"debug,omitempty"`
}

type mountOwnership struct {
	Path string `json:"path"`
	MountOwner
}

// MaybeRunStepDriver turns this process into the build step driver when the
// step container started it, then exits. The binary is bind-mounted into the
// container, so the steps need nothing from the image: no shell, no setpriv.
func MaybeRunStepDriver() {
	path := os.Getenv(stepPlanEnv)
	if path == "" {
		return
	}
	os.Exit(runStepDriver(path, os.Stdout, os.Stderr))
}

func runStepDriver(planPath string, stdout, stderr io.Writer) int {
	raw, err := os.ReadFile(planPath)
	if err != nil {
		fmt.Fprintf(stderr, "[sklp] build step driver: %v\n", err)
		return 1
	}
	var plan stepPlan
	if err := json.Unmarshal(raw, &plan); err != nil {
		fmt.Fprintf(stderr, "[sklp] build step driver: plan: %v\n", err)
		return 1
	}
	code := runPlanSteps(plan, "/", stdout, stderr)
	if plan.ExitFile != "" {
		if err := os.WriteFile(plan.ExitFile, []byte(strconv.Itoa(code)), 0o644); err != nil {
			fmt.Fprintf(stderr, "[sklp] build step driver: exit status: %v\n", err)
			return 1
		}
		return 0
	}
	return code
}

// runPlanSteps runs each step to completion and stops at the first one that
// fails, returning its status. root is where /etc/passwd and /etc/group are
// read, "/" inside the container.
func runPlanSteps(plan stepPlan, root string, stdout, stderr io.Writer) int {
	for _, o := range plan.Owners {
		if err := applyOwnership(filepath.Join(root, o.Path), o.MountOwner); err != nil {
			fmt.Fprintf(stderr, "[sklp] build step: cache mount %s: %v\n", o.Path, err)
			return 1
		}
	}
	for _, s := range plan.Steps {
		if plan.Debug {
			runDebugStep(plan.Env, s.Dir, stdout, stderr)
		}
		if code := runOneStep(plan, s, root, stdout, stderr); code != 0 {
			return code
		}
	}
	return 0
}

func runOneStep(plan stepPlan, s Step, root string, stdout, stderr io.Writer) int {
	if len(s.Argv) == 0 {
		fmt.Fprintln(stderr, "[sklp] build step: empty command")
		return 1
	}
	id, err := resolveRunUser(root, s.User)
	if err != nil {
		fmt.Fprintf(stderr, "[sklp] build step: USER %s: %v\n", s.User, err)
		return 1
	}
	env := stepEnv(plan, id)
	bin, err := lookPathIn(s.Argv[0], envValue(env, "PATH"))
	if err != nil {
		fmt.Fprintf(stderr, "[sklp] build step: %v\n", err)
		return 127
	}
	dir := s.Dir
	if dir == "" {
		dir = "/"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(stderr, "[sklp] build step: workdir %s: %v\n", dir, err)
		return 1
	}
	cmd := exec.Command(bin, s.Argv[1:]...)
	cmd.Args[0] = s.Argv[0]
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if !id.root() {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: id.uid, Gid: id.gid, Groups: id.groups}}
	}
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return exit.ExitCode()
	default:
		fmt.Fprintf(stderr, "[sklp] build step: %v\n", err)
		return 126
	}
}

func stepEnv(plan stepPlan, id runUser) []string {
	env := append([]string{}, plan.Env...)
	if id.uid == 0 {
		for _, kv := range plan.RootEnv {
			k, v, _ := strings.Cut(kv, "=")
			env = setEnv(env, k, v)
		}
	}
	if plan.HomeFromUser {
		env = setEnv(env, "HOME", id.home)
	}
	return env
}

func applyOwnership(path string, o MountOwner) error {
	if err := os.Chown(path, o.UID, o.GID); err != nil {
		return err
	}
	return os.Chmod(path, os.FileMode(o.Mode)&os.ModePerm|unixModeBits(o.Mode))
}

func unixModeBits(mode uint32) os.FileMode {
	var m os.FileMode
	if mode&syscall.S_ISUID != 0 {
		m |= os.ModeSetuid
	}
	if mode&syscall.S_ISGID != 0 {
		m |= os.ModeSetgid
	}
	if mode&syscall.S_ISVTX != 0 {
		m |= os.ModeSticky
	}
	return m
}

func runDebugStep(env []string, dir string, stdout, stderr io.Writer) {
	sh, err := lookPathIn("sh", envValue(env, "PATH"))
	if err != nil {
		return
	}
	if dir == "" {
		dir = "/"
	}
	cmd := exec.Command(sh, "-c", stepEnvDebugScript)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, stdout, stderr
	_ = cmd.Run()
}

func lookPathIn(name, path string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" {
			d = "."
		}
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: not found in PATH", name)
}

func envValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && k == key {
			return v
		}
	}
	return ""
}

func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k != key {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+value)
}

type runUser struct {
	uid, gid uint32
	groups   []uint32
	home     string
}

func (u runUser) root() bool { return u.uid == 0 && u.gid == 0 && len(u.groups) == 0 }

type passwdEntry struct {
	name     string
	uid, gid uint32
	home     string
}

// resolveRunUser reads a Dockerfile USER value (name or uid, optionally
// :group or :gid) against the rootfs at root, the way Docker resolves it: a
// name must exist in /etc/passwd, a bare uid need not, and the user's
// supplementary groups come from /etc/group.
func resolveRunUser(root, spec string) (runUser, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return runUser{home: "/root"}, nil
	}
	userPart, groupPart, hasGroup := strings.Cut(spec, ":")
	users, _ := readPasswd(filepath.Join(root, "etc/passwd"))
	var u runUser
	var name string
	if n, err := strconv.ParseUint(userPart, 10, 32); err == nil {
		u.uid = uint32(n)
		u.home = "/"
		for _, e := range users {
			if e.uid == u.uid {
				name, u.gid, u.home = e.name, e.gid, e.home
				break
			}
		}
	} else {
		found := false
		for _, e := range users {
			if e.name == userPart {
				name, u.uid, u.gid, u.home, found = e.name, e.uid, e.gid, e.home, true
				break
			}
		}
		if !found {
			return runUser{}, fmt.Errorf("no user %q in /etc/passwd", userPart)
		}
	}
	if u.uid == 0 && u.home == "/" {
		u.home = "/root"
	}
	groups, _ := readGroups(filepath.Join(root, "etc/group"))
	if hasGroup {
		gid, err := resolveGroup(groups, groupPart)
		if err != nil {
			return runUser{}, err
		}
		u.gid = gid
		return u, nil
	}
	if name != "" {
		for _, g := range groups {
			if g.gid != u.gid && containsName(g.members, name) {
				u.groups = append(u.groups, g.gid)
			}
		}
	}
	return u, nil
}

type groupEntry struct {
	name    string
	gid     uint32
	members []string
}

func resolveGroup(groups []groupEntry, spec string) (uint32, error) {
	if n, err := strconv.ParseUint(spec, 10, 32); err == nil {
		return uint32(n), nil
	}
	for _, g := range groups {
		if g.name == spec {
			return g.gid, nil
		}
	}
	return 0, fmt.Errorf("no group %q in /etc/group", spec)
}

func containsName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func readPasswd(path string) ([]passwdEntry, error) {
	var out []passwdEntry
	err := eachColonLine(path, func(f []string) {
		if len(f) < 6 {
			return
		}
		uid, err1 := strconv.ParseUint(f[2], 10, 32)
		gid, err2 := strconv.ParseUint(f[3], 10, 32)
		if err1 != nil || err2 != nil {
			return
		}
		out = append(out, passwdEntry{name: f[0], uid: uint32(uid), gid: uint32(gid), home: f[5]})
	})
	return out, err
}

func readGroups(path string) ([]groupEntry, error) {
	var out []groupEntry
	err := eachColonLine(path, func(f []string) {
		if len(f) < 3 {
			return
		}
		gid, err := strconv.ParseUint(f[2], 10, 32)
		if err != nil {
			return
		}
		g := groupEntry{name: f[0], gid: uint32(gid)}
		if len(f) > 3 && f[3] != "" {
			g.members = strings.Split(f[3], ",")
		}
		out = append(out, g)
	})
	return out, err
}

func eachColonLine(path string, fn func([]string)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fn(strings.Split(line, ":"))
	}
	return sc.Err()
}

// requireStaticDriver refuses a driver that needs a dynamic loader: it runs
// inside the image being built, which need not ship one, and the exec would
// fail with a bare "no such file or directory".
func requireStaticDriver(path string) error {
	f, err := elf.Open(path)
	if err != nil {
		return fmt.Errorf("step driver %s: %w", path, err)
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return fmt.Errorf("step driver %s is dynamically linked; build it with CGO_ENABLED=0", path)
		}
	}
	return nil
}
