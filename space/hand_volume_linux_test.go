//go:build linux

package space

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/lalternativefabrique/sklp/space/ociproc"
	"github.com/lalternativefabrique/sklp/space/spacenet"
)

func TestHandVolumesSharedReachesTheSubuidRange(t *testing.T) {
	id, err := ociproc.ResolveIdentity(os.Getuid(), os.Getgid())
	if err != nil || id.UIDCount < 1234 {
		t.Skipf("no delegated range: %v", err)
	}
	want, _ := id.HostUIDOf(1234)
	vol := filepath.Join(t.TempDir(), "vol")
	if err := os.Mkdir(vol, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = spacenet.RemoveAllAsRoot(vol) })
	if err := handVolumesShared([]string{vol}, want, 1234); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Lstat(vol)
	if got := int(fi.Sys().(*syscall.Stat_t).Uid); got != want {
		t.Fatalf("volume owned by %d, want %d (container uid 1234)", got, want)
	}
}
