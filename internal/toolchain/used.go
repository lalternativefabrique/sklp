package toolchain

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const UsedMarker = ".sklp-used"

// MarkUsed stamps the <tool>/<version> dir that holds binDir, so a collector
// can tell the versions a pipeline still resolves from the ones left behind.
func MarkUsed(cacheDir, binDir string) {
	rel, err := filepath.Rel(cacheDir, binDir)
	if err != nil {
		return
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 || parts[0] == ".." || parts[0] == "." {
		return
	}
	marker := filepath.Join(cacheDir, parts[0], parts[1], UsedMarker)
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		return
	}
	now := time.Now()
	_ = os.Chtimes(marker, now, now)
}
