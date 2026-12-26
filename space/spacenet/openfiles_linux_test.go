//go:build linux

package spacenet

import (
	"os"
	"os/exec"
	"testing"
)

func TestOpenFilesCountsAProcessAgainstItsSoftLimit(t *testing.T) {
	cmd := exec.Command("sh", "-c", "ulimit -Sn 256; exec 7</dev/null 8</dev/null; echo ready; exec sleep 30")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if _, err := out.Read(make([]byte, 16)); err != nil {
		t.Fatal(err)
	}

	open, limit, err := openFiles(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if limit != 256 {
		t.Errorf("limit = %d, want 256", limit)
	}
	if open < 5 {
		t.Errorf("open = %d, want at least the 5 descriptors the process holds", open)
	}
}

func TestOpenFilesFailsForAProcessThatIsGone(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openFiles(cmd.Process.Pid); !os.IsNotExist(err) {
		t.Fatalf("err = %v, want not exist", err)
	}
}
