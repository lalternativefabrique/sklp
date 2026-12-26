//go:build linux

package spacenet

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// openFiles counts the descriptors a process holds and reads its soft limit.
// slirp4netns holds one per outbound flow of the space, so at the limit every
// new connection of the space fails, DNS included.
func openFiles(pid int) (open, limit int, err error) {
	entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return 0, 0, err
	}
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/limits", pid))
	if err != nil {
		return 0, 0, err
	}
	for line := range strings.Lines(string(raw)) {
		rest, ok := strings.CutPrefix(line, "Max open files")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			break
		}
		if fields[0] == "unlimited" {
			return len(entries), 0, nil
		}
		limit, err = strconv.Atoi(fields[0])
		return len(entries), limit, err
	}
	return 0, 0, fmt.Errorf("no open-file limit for process %d", pid)
}
