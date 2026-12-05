//go:build linux

package pinned

import (
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func startFromDyingThread(t *testing.T, start func(*exec.Cmd) error) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	errCh := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		errCh <- start(cmd)
	}()
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func exitedWithin(cmd *exec.Cmd, d time.Duration) bool {
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

func TestPlainStartDiesWithItsThread(t *testing.T) {
	for range 5 {
		if exitedWithin(startFromDyingThread(t, (*exec.Cmd).Start), 500*time.Millisecond) {
			return
		}
	}
	t.Fatal("a child started from a thread the runtime destroys should get its Pdeathsig")
}

func TestStartSurvivesTheCallingThread(t *testing.T) {
	for range 5 {
		if cmd := startFromDyingThread(t, Start); exitedWithin(cmd, 500*time.Millisecond) {
			t.Fatalf("child started by Start died with the thread that called it: %v", cmd.ProcessState)
		}
	}
}
