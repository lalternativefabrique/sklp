package runnerbuild

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

func TestResolveRunUser(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "etc"), 0o755)
	os.WriteFile(filepath.Join(root, "etc/passwd"), []byte("root:x:0:0:root:/root:/bin/sh\napp:x:1001:1001::/home/app:/bin/sh\n"), 0o644)
	os.WriteFile(filepath.Join(root, "etc/group"), []byte("root:x:0:\napp:x:1001:\nwww:x:33:app,other\nsudo:x:27:other\n"), 0o644)
	for _, c := range []struct {
		spec   string
		uid    uint32
		gid    uint32
		groups []uint32
		home   string
	}{
		{"", 0, 0, nil, "/root"},
		{"root", 0, 0, nil, "/root"},
		{"app", 1001, 1001, []uint32{33}, "/home/app"},
		{"1001", 1001, 1001, []uint32{33}, "/home/app"},
		{"app:www", 1001, 33, nil, "/home/app"},
		{"4242", 4242, 0, nil, "/"},
		{"4242:4243", 4242, 4243, nil, "/"},
	} {
		got, err := resolveRunUser(root, c.spec)
		if err != nil {
			t.Errorf("%q: %v", c.spec, err)
			continue
		}
		if got.uid != c.uid || got.gid != c.gid || !slices.Equal(got.groups, c.groups) || got.home != c.home {
			t.Errorf("%q: got %+v, want uid %d gid %d groups %v home %s", c.spec, got, c.uid, c.gid, c.groups, c.home)
		}
	}
	for _, bad := range []string{"nobody", "app:nogroup"} {
		if _, err := resolveRunUser(root, bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func runSteps(t *testing.T, steps ...Step) (int, string) {
	t.Helper()
	var out bytes.Buffer
	plan := stepPlan{Env: []string{"PATH=/usr/bin:/bin"}, Steps: steps}
	code := runPlanSteps(plan, t.TempDir(), &out, &out)
	return code, out.String()
}

func sh(cmd string) Step { return Step{Argv: []string{"/bin/sh", "-c", cmd}} }

func TestRunPlanSteps_AFailureInsideAnAndListStopsTheBuild(t *testing.T) {
	code, out := runSteps(t, sh(`false && echo never`), sh(`echo second-ran`))
	if code != 1 || bytes.Contains([]byte(out), []byte("second-ran")) {
		t.Fatalf("code %d, out %q: a failing RUN must stop the build", code, out)
	}
}

func TestRunPlanSteps_ShellStateDoesNotLeakBetweenSteps(t *testing.T) {
	code, out := runSteps(t, sh(`export LEAKED=yes; set -u`), sh(`echo "leaked=${LEAKED:-no} ${NOT_SET:-unset-ok}"`), sh(`false; echo no-set-e`))
	if code != 0 || out != "leaked=no unset-ok\nno-set-e\n" {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestRunPlanSteps_ExecFormNeedsNoShellAndKeepsItsStatus(t *testing.T) {
	dir := t.TempDir()
	code, _ := runSteps(t, Step{Argv: []string{"touch", "made"}, Dir: dir}, Step{Argv: []string{"sh", "-c", "exit 7"}})
	if code != 7 {
		t.Fatalf("code %d, want the step's own 7", code)
	}
	if _, err := os.Stat(filepath.Join(dir, "made")); err != nil {
		t.Fatal("exec-form step did not run in its Dir")
	}
	if code, out := runSteps(t, Step{Argv: []string{"no-such-binary"}}); code != 127 || out == "" {
		t.Fatalf("missing binary: code %d out %q, want 127 and a message", code, out)
	}
}

func TestStepEnv_StandardCacheEnvIsForRootOnly(t *testing.T) {
	plan := stepPlan{
		Env:          []string{"PATH=/usr/bin:/bin", "HOME=/root"},
		RootEnv:      []string{"npm_config_cache=/root/.npm"},
		HomeFromUser: true,
	}
	root := stepEnv(plan, runUser{home: "/root"})
	if envValue(root, "npm_config_cache") != "/root/.npm" {
		t.Errorf("root step lost the standard npm cache: %v", root)
	}
	user := stepEnv(plan, runUser{uid: 1000, gid: 1000, home: "/home/node"})
	if envValue(user, "npm_config_cache") != "" || envValue(user, "HOME") != "/home/node" {
		t.Errorf("non-root step must keep its own HOME and no /root cache: %v", user)
	}
	if envValue(plan.Env, "npm_config_cache") != "" {
		t.Error("stepEnv must not write through to the plan")
	}
}

func TestRunPlanSteps_AppliesMountOwnersBeforeTheSteps(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("chown needs root")
	}
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "cache"), 0o755)
	plan := stepPlan{
		Env:    []string{"PATH=/usr/bin:/bin"},
		Owners: []mountOwnership{{Path: "/cache", MountOwner: MountOwner{UID: 1000, GID: 1001, Mode: 0o1770}}},
		Steps:  []Step{{Argv: []string{"true"}}},
	}
	var log bytes.Buffer
	if code := runPlanSteps(plan, root, &log, &log); code != 0 {
		t.Fatalf("code %d: %s", code, log.String())
	}
	fi, err := os.Stat(filepath.Join(root, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	if st.Uid != 1000 || st.Gid != 1001 || fi.Mode().Perm() != 0o770 || fi.Mode()&os.ModeSticky == 0 {
		t.Fatalf("cache dir %v %d:%d, want drwxrwx--T 1000:1001", fi.Mode(), st.Uid, st.Gid)
	}
}
