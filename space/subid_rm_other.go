//go:build !linux

package space

import (
	"fmt"
	"os"
)

// subidRemoveAll is plain os.RemoveAll off Linux (no userns/subid mapping).
var subidRemoveAll = func(path string) error { return os.RemoveAll(path) }

var subidCopyTree = func(src, dst string) error {
	return fmt.Errorf("copy %s: moving a volume needs Linux", src)
}
