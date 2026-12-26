//go:build linux

package pinned

import (
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"
)

type child struct {
	cmd    *exec.Cmd
	exited chan struct{}
}

func startFromDyingThread(t *testing.T, start func(*exec.Cmd) error) child {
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
	c := child{cmd: cmd, exited: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(c.exited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-c.exited })
	return c
}

func exitedWithin(c child, d time.Duration) bool {
	select {
	case <-c.exited:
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
		if c := startFromDyingThread(t, Start); exitedWithin(c, 500*time.Millisecond) {
			t.Fatalf("child started by Start died with the thread that called it: %v", c.cmd.ProcessState)
		}
	}
}
