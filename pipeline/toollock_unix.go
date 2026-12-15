//go:build unix

package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// skt installs in place, so two runs sharing a tools cache must not install the
// same tool at once.
func lockToolInstall(cacheDir, name, version string) (func(), error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("tools cache %s: %w", cacheDir, err)
	}
	path := filepath.Join(cacheDir, ".install-"+name+"@"+version+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("tool install lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("tool install lock: %w", err)
	}
	return func() { _ = f.Close() }, nil
}
