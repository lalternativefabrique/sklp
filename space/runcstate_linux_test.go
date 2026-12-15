package space

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func selfStart(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(raw)[strings.LastIndexByte(string(raw), ')')+1:])[19]
}

func writeState(t *testing.T, root, id string, pid int, start string) string {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"id":%q,"init_process_pid":%d,"init_process_start":%s,"cgroup_paths":{},"config":{"labels":["bundle=/b/%s"]}}`, id, pid, start, id)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestRuncStateStatus(t *testing.T) {
	root := t.TempDir()
	start := selfStart(t)
	writeState(t, root, "live", os.Getpid(), start)
	fifoDir := writeState(t, root, "pending", os.Getpid(), start)
	if err := os.WriteFile(filepath.Join(fifoDir, "exec.fifo"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeState(t, root, "reused", os.Getpid(), start+"1")
	writeState(t, root, "gone", 0, "0")

	for id, want := range map[string]string{"live": "running", "pending": "created", "reused": "stopped", "gone": "stopped"} {
		if got := containerStatus("/nonexistent/runc", root, id); got != want {
			t.Errorf("%s: status %q, want %q", id, got, want)
		}
	}
	if pid := containerInitPID("/nonexistent/runc", root, "live"); pid != os.Getpid() {
		t.Errorf("live pid = %d", pid)
	}
	if pid := containerInitPID("/nonexistent/runc", root, "reused"); pid != 0 {
		t.Errorf("stopped container pid = %d, want 0", pid)
	}
	if b := bundlePath("/nonexistent/runc", root, "live"); b != "/b/live" {
		t.Errorf("bundle = %q", b)
	}
}

func TestListContainersReadsStateRoot(t *testing.T) {
	root := t.TempDir()
	writeState(t, root, "a", 0, "0")
	writeState(t, root, "b", 0, "0")
	if err := os.MkdirAll(filepath.Join(root, "no-state"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(listContainers("/nonexistent/runc", root), ",")
	if got != "a,b" {
		t.Fatalf("listContainers = %q, want a,b", got)
	}
}

func TestReadRuncStateRejectsPathIDs(t *testing.T) {
	root := t.TempDir()
	writeState(t, root, "x", 0, "0")
	for _, id := range []string{"", ".", "..", "../x", "x/.."} {
		if _, ok := readRuncState(filepath.Join(root, "x"), id); ok {
			t.Errorf("id %q accepted", id)
		}
	}
}
