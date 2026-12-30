package space

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBoundRootfsDigest(t *testing.T) {
	for name, tc := range map[string]struct{ line, want string }{
		"cache on the system disk": {"76 40 8:1 /home/a/.cache/sklp/embedded-runtime/rootfs/8884ac / ro,relatime - ext4 /dev/sda1 rw", "8884ac"},
		"cache on its own disk":    {"76 40 8:16 /sklp-cache/embedded-runtime/rootfs/8884ac / ro,relatime - ext4 /dev/sdb rw", "8884ac"},
		"already deleted":          {"76 40 8:1 /home/a/.cache/sklp/embedded-runtime/rootfs/8884ac//deleted / ro,relatime - ext4 /dev/sda1 rw", "8884ac"},
		"overlay":                  {"1435 1328 0:161 / / rw,relatime - overlay overlay rw,lowerdir=/c/rootfs/8884ac,upperdir=/c/u", ""},
		"unrelated":                {"78 76 0:36 / /proc rw,relatime - proc proc rw", ""},
		"empty":                    {"", ""},
	} {
		if got := boundRootfsDigest(tc.line); got != tc.want {
			t.Errorf("%s: boundRootfsDigest = %q, want %q", name, got, tc.want)
		}
	}
}

func TestImageGC_KeepsRootfsBoundByARunningContainer(t *testing.T) {
	root := gcFixture(t, nil, nil, []string{"gateway", "unused"})
	age(t, root, "gateway")
	age(t, root, "unused")

	dir := filepath.Join(root, "rootfs", "gateway")
	cmd := exec.Command("unshare", "-rm", "sh", "-c", `mount --bind "$1" "$1" && echo ready && exec cat`, "sh", dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("unshare unavailable: %v", err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Wait() })
	if line, _ := bufio.NewReader(stdout).ReadString('\n'); line != "ready\n" {
		t.Skip("unprivileged bind mount unavailable")
	}

	if _, err := ImageGC(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bin", "sh")); err != nil {
		t.Errorf("rootfs of a running container was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "rootfs", "unused")); !os.IsNotExist(err) {
		t.Errorf("unused rootfs was kept: %v", err)
	}
}
