//go:build !linux

package main

import (
	"io"

)

// writeBuildCacheStatus has nothing to report where images are not built natively.
func writeBuildCacheStatus(io.Writer) {}
