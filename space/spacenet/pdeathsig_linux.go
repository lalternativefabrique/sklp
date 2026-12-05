//go:build linux

package spacenet

import (
	"os/exec"

	"github.com/lalternativefabrique/sklp/space/pinned"
)

func startPinned(cmd *exec.Cmd) error { return pinned.Start(cmd) }
