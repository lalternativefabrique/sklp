package runnerbuild

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lalternativefabrique/sklp/space/embed"
	"github.com/lalternativefabrique/sklp/space/ociproc"
)

const (
	stepBundlePrefix = "stepbundle-"
	stepOwnerFile    = "owner.pid"
	// A bundle from before owner files were written is only presumed dead
	// once no build could plausibly still be running it.
	ownerlessStepMaxAge = 6 * time.Hour
)

func stepContainerID(bundle string) string { return "sklp-build-" + filepath.Base(bundle) }

func writeStepOwner(bundle string) error {
	return os.WriteFile(filepath.Join(bundle, stepOwnerFile), []byte(strconv.Itoa(os.Getpid())), 0o644)
}

// ReapOrphanSteps stops the build steps whose sklp process is gone. A step's
// container lives in its own cgroup, so a publish that dies without running
// its teardown leaves the step running, possibly for hours.
func ReapOrphanSteps(cacheRoot string, dryRun bool) ([]string, error) {
	bundles, err := orphanStepBundles(cacheRoot, time.Now())
	if err != nil || len(bundles) == 0 || dryRun {
		return stepIDs(bundles), err
	}
	runcBin, err := embed.ExtractRunc(cacheRoot)
	if err != nil {
		return nil, err
	}
	runcRoot := filepath.Join(cacheRoot, "runc-build-state")
	for _, b := range bundles {
		ociproc.KillContainer(runcBin, runcRoot, stepContainerID(b))
		_ = os.RemoveAll(b)
	}
	return stepIDs(bundles), nil
}

func orphanStepBundles(cacheRoot string, now time.Time) ([]string, error) {
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), stepBundlePrefix) {
			continue
		}
		dir := filepath.Join(cacheRoot, e.Name())
		if stepOrphaned(dir, now) {
			out = append(out, dir)
		}
	}
	return out, nil
}

func stepOrphaned(bundle string, now time.Time) bool {
	raw, err := os.ReadFile(filepath.Join(bundle, stepOwnerFile))
	if err != nil {
		info, serr := os.Stat(bundle)
		return serr == nil && now.Sub(info.ModTime()) > ownerlessStepMaxAge
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return true
	}
	err = syscall.Kill(pid, 0)
	return err != nil && err != syscall.EPERM
}

func stepIDs(dirs []string) []string {
	out := make([]string, len(dirs))
	for i, d := range dirs {
		out[i] = stepContainerID(d)
	}
	return out
}
