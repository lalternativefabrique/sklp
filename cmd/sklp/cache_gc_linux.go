//go:build linux

package main

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/lalternativefabrique/sklp/internal/plan"
	"github.com/lalternativefabrique/sklp/space"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

// runLightClean reclaims only what nothing uses: CI tool caches of deleted
// checkouts then the least-recently-used ones over budget, runners over
// budget, images unused for a week, the publish build cache over budget, and
// toolchain versions and CI shared caches idle for 30 days.
// Anything held by a live space, CI or build is kept.
func runLightClean(out, errOut io.Writer, dry bool) int {
	rc := runCacheGC(out, errOut, space.ToolcacheGCOpts{
		Orphans: true, MaxBytes: space.DefaultToolcacheBudget(), DryRun: dry,
	})
	if rrc := runRunnerGC(out, errOut, space.RunnerGCOpts{
		Partial: true, MaxBytes: space.DefaultRunnerBudget(), DryRun: dry,
	}); rrc != 0 {
		return rrc
	}
	if irc := runImageGC(out, errOut, dry); irc != 0 {
		return irc
	}
	if src := runStepReap(out, errOut, plan.NativeImageCacheRoot(), dry); src != 0 {
		return src
	}
	if brc := runBuildCacheGC(out, errOut, plan.NativeImageCacheRoot(), dry); brc != 0 {
		return brc
	}
	if trc := runStaleCacheGC(out, errOut, dry); trc != 0 {
		return trc
	}
	return rc
}

func runStaleCacheGC(out, errOut io.Writer, dry bool) int {
	shared, err := space.CollectIdleShared(dry)
	if err != nil {
		fmt.Fprintf(errOut, "sklp clean light: %v\n", err)
		return 1
	}
	rc := reportStaleCache(out, errOut, "unused toolchains", space.CollectToolchains(space.ToolchainCacheDirs(), dry), dry)
	if src := reportStaleCache(out, errOut, "idle CI shared cache", shared, dry); src != 0 {
		rc = src
	}
	return rc
}

func reportStaleCache(out, errOut io.Writer, label string, res space.StaleCacheResult, dry bool) int {
	verb := "reclaimed"
	if dry {
		verb = "would reclaim"
	}
	for _, e := range res.Removed {
		fmt.Fprintf(out, "  %-48s %10s  unused since %s\n", e.Path, humanBytes(e.Size), e.LastUsed.Format("2006-01-02"))
	}
	fmt.Fprintf(out, "%s: %s %s from %d dir(s)\n", label, verb, humanBytes(res.FreedBytes), len(res.Removed))
	if len(res.Errors) == 0 {
		return 0
	}
	paths := make([]string, 0, len(res.Errors))
	for p := range res.Errors {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	fmt.Fprintf(errOut, "sklp clean light: could not remove %s\n", strings.Join(paths, ", "))
	return 1
}

func runStepReap(out, errOut io.Writer, root string, dry bool) int {
	ids, err := runnerbuild.ReapOrphanSteps(root, dry)
	if err != nil {
		fmt.Fprintf(errOut, "sklp clean light: build steps: %v\n", err)
		return 1
	}
	if len(ids) == 0 {
		return 0
	}
	verb := "stopped"
	if dry {
		verb = "would stop"
	}
	fmt.Fprintf(out, "build steps: %s %d left running by a dead publish: %s\n", verb, len(ids), strings.Join(ids, ", "))
	return 0
}

// runCacheGC executes a collection pass and renders it. Split from the verb
// shell so tests capture the output without spawning a subprocess.
func runCacheGC(out, errOut io.Writer, opts space.ToolcacheGCOpts) int {
	res, err := space.CollectToolcache(opts)
	if err != nil {
		fmt.Fprintf(errOut, "sklp clean light: %v\n", err)
		return 1
	}
	verb := "reclaimed"
	if opts.DryRun {
		verb = "would reclaim"
	}
	for _, b := range res.Removed {
		reason := "checkout gone: " + b.Origin.Repo
		if !b.Known {
			reason = "over budget (no recorded checkout)"
		} else if !b.Orphan {
			reason = "over budget, least recently used"
		}
		fmt.Fprintf(out, "  %-32s %10s  %s\n", b.Name, humanBytes(b.Size), reason)
	}
	fmt.Fprintf(out, "ci-toolcache: %s %s from %d bucket(s), %d kept\n",
		verb, humanBytes(res.ReclaimedFor), len(res.Removed), len(res.Kept))
	if n := len(res.SkippedLive); n > 0 {
		fmt.Fprintf(out, "  %d bucket(s) held by a live space, left in place\n", n)
	}
	if len(res.Errors) > 0 {
		names := make([]string, 0, len(res.Errors))
		for n := range res.Errors {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Fprintf(errOut, "sklp clean light: could not remove %d bucket(s): %s\n", len(names), strings.Join(names, ", "))
		return 1
	}
	return 0
}

// runImageGC executes an image-cache collection pass and renders it. Unlike
// the two budget-driven collectors above, eligibility here is referential and
// generational: an extracted image goes when nothing uses it — no space
// manifest names it, no process holds it as an overlay lower — and it is not
// among the newest few generations of its own repository. There is no size to
// tune, only that per-service count.
func runImageGC(out, errOut io.Writer, dry bool) int {
	res, err := space.ImageGC(dry)
	if err != nil {
		fmt.Fprintf(errOut, "sklp clean light: %v\n", err)
		return 1
	}
	verb := "reclaimed"
	if dry {
		verb = "would reclaim"
	}
	for _, r := range res.Removed {
		fmt.Fprintf(out, "  %-32s %10s  %s\n", short(r.Digest), humanBytes(r.Size), r.Reason)
	}
	fmt.Fprintf(out, "image cache: %s %s from %d image(s), %d live, %d recent\n",
		verb, humanBytes(res.FreedBytes), len(res.Removed), res.KeptLive, res.KeptRecent)
	if res.EvictedOverKeep > 0 {
		fmt.Fprintf(out, "  %d image(s) past the %d kept per service\n", res.EvictedOverKeep, space.ImageGCKeepPerRepo())
	}
	if res.KeptMounted > 0 {
		fmt.Fprintf(out, "  %d image(s) still mounted by a container, left in place\n", res.KeptMounted)
	}
	return 0
}

// writeBuildCacheStatus reports the machine-wide cache of image builds, which
// every repo on the host shares.
func writeBuildCacheStatus(w io.Writer) {
	root := plan.NativeImageCacheRoot()
	usage := space.MeasureBuildCache(root)
	if len(usage) == 0 {
		return
	}
	var total int64
	for _, u := range usage {
		total += u.Size
	}
	fmt.Fprintf(w, "image-build cache (all repos):\n  root:    %s\n  size:    %s\n", root, humanBytes(total))
	for _, u := range usage {
		if u.Entries > 0 {
			fmt.Fprintf(w, "  %-17s %s (%d)\n", u.Name+":", humanBytes(u.Size), u.Entries)
			continue
		}
		fmt.Fprintf(w, "  %-17s %s\n", u.Name+":", humanBytes(u.Size))
	}
}

func runBuildCacheGC(out, errOut io.Writer, root string, dry bool) int {
	res, err := space.CollectBuildCache(root, space.BuildCacheGCOpts{DryRun: dry})
	if err != nil {
		fmt.Fprintf(errOut, "sklp clean light: %v\n", err)
		return 1
	}
	if res.Busy {
		fmt.Fprintln(out, "image-build cache: an image build is running, left as is")
		return 0
	}
	verb := "reclaimed"
	if dry {
		verb = "would reclaim"
	}
	for _, r := range res.Removed {
		fmt.Fprintf(out, "  %-32s %10s  %s\n", r.Name, humanBytes(r.Size), r.Reason)
	}
	fmt.Fprintf(out, "image-build cache: %s %s, %d base image(s) kept\n", verb, humanBytes(res.FreedBytes), res.Kept)
	return 0
}

// short truncates a digest for display, as image tooling conventionally does.
func short(digest string) string {
	if len(digest) > 12 {
		return digest[:12]
	}
	return digest
}

// runRunnerGC executes a runner-rootfs collection pass and renders it. Split
// from the verb shell so tests capture the output without spawning a
// subprocess.
func runRunnerGC(out, errOut io.Writer, opts space.RunnerGCOpts) int {
	res, err := space.CollectRunner(opts)
	if err != nil {
		fmt.Fprintf(errOut, "sklp clean light: %v\n", err)
		return 1
	}
	verb := "reclaimed"
	if opts.DryRun {
		verb = "would reclaim"
	}
	for _, r := range res.Removed {
		fmt.Fprintf(out, "  %-32s %10s  %s\n", r.Hash, humanBytes(r.Size), r.EvictionReason())
	}
	fmt.Fprintf(out, "runner cache: %s %s from %d rootfs(es), %d kept\n",
		verb, humanBytes(res.ReclaimedFor), len(res.Removed), len(res.Kept))
	if n := len(res.SkippedLive); n > 0 {
		fmt.Fprintf(out, "  %d rootfs(es) in use by a run or space, left in place\n", n)
	}
	if len(res.Errors) > 0 {
		names := make([]string, 0, len(res.Errors))
		for n := range res.Errors {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Fprintf(errOut, "sklp clean light: could not remove %d rootfs(es): %s\n", len(names), strings.Join(names, ", "))
		return 1
	}
	return 0
}
