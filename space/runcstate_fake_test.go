package space

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// writeRuncContainer seeds a container in runc's own layout,
// <root>/<id>/state.json, whose init is a sleep child so it reads as running
// and a test that signals it never reaches the test process.
func writeRuncContainer(t *testing.T, root, id string) error {
	t.Helper()
	init := exec.Command("sleep", "300")
	if err := init.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() { _ = init.Wait(); close(done) }()
	t.Cleanup(func() { _ = init.Process.Kill(); <-done })

	start := "0"
	if raw, err := os.ReadFile("/proc/" + strconv.Itoa(init.Process.Pid) + "/stat"); err == nil {
		if f := strings.Fields(string(raw)[strings.LastIndexByte(string(raw), ')')+1:]); len(f) > 19 {
			start = f[19]
		}
	}
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	body := fmt.Sprintf(`{"id":%q,"init_process_pid":%d,"init_process_start":%s,"cgroup_paths":{},"config":{"labels":[]}}`, id, init.Process.Pid, start)
	return os.WriteFile(filepath.Join(dir, "state.json"), []byte(body), 0o600)
}
