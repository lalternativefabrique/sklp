//go:build linux

package space

import "github.com/lalternativefabrique/sklp/space/spacenet"

// handToContainerID gives an operator-owned path to a container id of the
// shared mapping, through the subuid helper: the operator may not chown into
// its own subuid range directly.
var handToContainerID = func(path string, containerID int) error {
	return spacenet.RetargetTreeOwner(path, 0, containerID)
}
