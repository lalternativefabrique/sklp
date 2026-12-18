package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/lalternativefabrique/sklp/devstack"
	"github.com/lalternativefabrique/sklp/internal/cli"
	"github.com/lalternativefabrique/sklp/internal/plan"
	"github.com/lalternativefabrique/sklp/space"
	"github.com/lalternativefabrique/sklp/space/spacenet"
)

// cleanCommand declares `sklp clean`. Nothing is removed unless a scope is
// named: a bare run sizes every scope and prints the commands. The host
// toolchain cache (~/.cache/skt) is owned by skt and never touched.
func cleanCommand() cli.Command {
	return cli.Command{
		Name:  "clean",
		Short: "Free disk space: light (low impact), or by system: dev, ci, runners, publish, images, spaces, all (bare: sizes only)",
		Long: "Without a scope, print what each scope holds, what removing it slows down, and delete nothing.\n\n" +
			"  light    low impact: only what nothing uses (build steps of a dead publish, old CI caches and runners over budget, images unused\n" +
			"           for a week, publish build cache over budget, toolchain versions unused for 30 days); safe while sklp dev, a CI\n" +
			"           or a publish runs\n" +
			"  dev      sklp dev Go/pnpm caches: the next sklp dev recompiles\n" +
			"  ci       CI tool caches (Go, pnpm, cargo, CEF, skt tools): the next CIs run cold\n" +
			"  runners  CI runner rootfs per space.yaml + orphaned processes: each repo's next CI rebuilds its runner\n" +
			"  publish  Dockerfile base images, step cache, Go/npm build caches: the next publishes run cold\n" +
			"  images   images of spaces, sklp dev and the CI base: re-pulled at next start, drops every space's overlay\n" +
			"  spaces   idle spaces WITH their named volumes: destroys data (Postgres, NATS); asks first\n" +
			"  all      dev, ci, runners, publish and images (never spaces)\n\n" +
			"Scopes combine (`sklp clean dev runners`). Running deployments are always kept.\n" +
			"To remove a single image, use `sklp image list` and `sklp image rm`.\n" +
			"Every scope is machine-global: caches are shared by all repositories on this host.",
		Positionals: []cli.Positional{{Name: "scope", Variadic: true}},
		Flags: []cli.Flag{
			{Name: "dry-run", Type: cli.BoolFlag, Usage: "print what would be removed, delete nothing"},
			{Name: "force", Type: cli.BoolFlag, Usage: "skip the confirmation prompt", Aliases: []string{"f"}},
		},
		Run: func(_ context.Context, args cli.Args) int {
			opts, err := parseCleanScopes(args.Positionals())
			if err != nil {
				fmt.Fprintf(os.Stderr, "sklp clean: %v\n", err)
				return 2
			}
			opts.dryRun = args.Bool("dry-run")
			opts.force = args.Bool("force")
			if opts.none() && !opts.light {
				printCleanScopes(os.Stdout)
				return 0
			}
			if opts.light {
				if rc := runLightClean(os.Stdout, os.Stderr, opts.dryRun); rc != 0 || opts.none() {
					return rc
				}
			}
			return runClean(os.Stdout, os.Stdin, opts)
		},
	}
}

type cleanOpts struct {
	light   bool
	runners bool
	ci      bool
	dev     bool
	publish bool
	images  bool
	spaces  bool
	dryRun  bool
	force   bool
}

func (o cleanOpts) none() bool {
	return !o.runners && !o.ci && !o.dev && !o.publish && !o.images && !o.spaces
}

func parseCleanScopes(scopes []string) (cleanOpts, error) {
	var o cleanOpts
	for _, s := range scopes {
		switch s {
		case "light":
			o.light = true
		case "runners":
			o.runners = true
		case "ci":
			o.ci = true
		case "dev":
			o.dev = true
		case "publish":
			o.publish = true
		case "images":
			o.images = true
		case "spaces":
			o.spaces = true
		case "all":
			o.runners, o.ci, o.dev, o.publish, o.images = true, true, true, true, true
		default:
			return o, fmt.Errorf("unknown scope %q (light, dev, ci, runners, publish, images, spaces, all)", s)
		}
	}
	return o, nil
}

// needsConfirm gates the prompt on reaching deployment state: every other
// scope only drops what a rebuild recreates, and asking there would train the
// operator to confirm blindly.
func (o cleanOpts) needsConfirm() bool { return o.spaces }

func printCleanScopes(out io.Writer) {
	runners, ci, images, err := space.CleanScopeDirs()
	if err != nil {
		fmt.Fprintf(out, "sklp clean: %v\n", err)
		return
	}
	rows := []struct {
		scope, slows string
		size         func() string
	}{
		{"dev", "the next sklp dev recompiles", func() string { return humanBytes(space.DirsSize(devstack.BuildCacheDir())) }},
		{"ci", "every next CI runs cold (downloads, full compile)", func() string { return humanBytes(space.DirsSize(ci...)) }},
		{"runners", "each repo's next CI rebuilds its runner (minutes, once)", func() string { return humanBytes(space.DirsSize(runners...)) }},
		{"publish", "every next publish re-pulls its bases and recompiles", func() string { return humanBytes(space.DirsSize(plan.NativeImageCacheRoot())) }},
		{"images", "spaces, sklp dev and CI re-pull their images at next start", func() string { return humanBytes(space.DirsSize(images...)) }},
		{"spaces", "destroys data: idle spaces and their volumes", func() string { return fmt.Sprintf("%d idle", len(idleSpaceNames())) }},
	}
	fmt.Fprintln(out, "sklp clean — nothing deleted. Name what to remove (sizing…):")
	fmt.Fprintf(out, "  %-21s %10s  %s\n", "", "SIZE", "IF REMOVED")
	sizes := make([]chan string, len(rows))
	for i, r := range rows {
		sizes[i] = make(chan string, 1)
		go func(c chan<- string, f func() string) { c <- f() }(sizes[i], r.size)
	}
	fmt.Fprintf(out, "  sklp clean %-10s %10s  %s\n", "light", "", "low impact: only what nothing uses, nothing running slows down")
	for i, r := range rows {
		fmt.Fprintf(out, "  sklp clean %-10s %10s  %s\n", r.scope, <-sizes[i], r.slows)
	}
	fmt.Fprintln(out, "  sklp clean all        dev + ci + runners + publish + images, never spaces")
	fmt.Fprintln(out, "One image at a time: sklp image list / sklp image rm. Sizes can undercount subuid-owned dirs.")
}

// runClean plans, previews, confirms when the selection reaches deployment state
// or data, then applies. Returns the process exit code.
func runClean(out io.Writer, in io.Reader, opts cleanOpts) int {
	protected := liveDeploymentCgroups()
	var procPlan spacenet.OrphanProcReapResult
	var cgPlan spacenet.CgroupReapResult
	var unownedPlan spacenet.CgroupReapResult
	if opts.runners {
		procPlan = spacenet.ReapOrphanProcs(true)
		cgPlan = spacenet.ReapOrphanCgroups(protected, true, nil, nil)
		unownedPlan = spacenet.ReapUnownedCgroups(knownSpacePrefixes(), protected, true, nil, nil)
	}

	fmt.Fprintln(out, "sklp clean — plan:")
	if opts.runners {
		printProcPlan(out, procPlan)
		printCgroupPlan(out, cgPlan)
		printUnownedCgroupPlan(out, notIn(unownedPlan.EmptyRemoved, cgPlan.EmptyRemoved))
	}
	if labels := cleanCacheLabels(opts); len(labels) > 0 {
		fmt.Fprintf(out, "  CACHES: %s\n", strings.Join(labels, ", "))
	}
	if opts.spaces {
		printIdleSpacePlan(out, idleSpaceNames())
	}
	if kept := notIn(cgPlan.Protected, unownedPlan.EmptyRemoved); len(kept) > 0 {
		sort.Strings(kept)
		fmt.Fprintf(out, "  PROTECTED (kept — live deployment): %s\n", strings.Join(dedup(kept), ", "))
	}

	if opts.dryRun {
		fmt.Fprintln(out, "\nNothing deleted (--dry-run). Re-run without --dry-run to apply.")
		return 0
	}
	if opts.needsConfirm() && !opts.force && !confirmDestructive(out, in) {
		fmt.Fprintln(out, "aborted.")
		return 0
	}

	rc := 0
	if opts.runners {
		spacenet.ReapOrphanProcs(false)
		spacenet.ReapOrphanCgroups(protected, false, killPid, os.Remove)
		// Recompute the owned prefixes at apply time: a space could have been torn
		// down since the plan, and a stale prefix would shield a cgroup that is now
		// unreachable — exactly the leak this pass exists to clear.
		spacenet.ReapUnownedCgroups(knownSpacePrefixes(), protected, false, killPid, os.Remove)
	}

	if opts.spaces {
		// reg.Purge keeps every space with a running container, so this never
		// stops a live deployment. It is also the only correct teardown path: a
		// bare RemoveAll on spaces/ would leave overlay mounts behind.
		if reg, err := newSpaceRegistry(); err == nil {
			ctx := context.Background()
			volumes := volumesBySpace(ctx, reg)
			if reaped, perr := reg.Purge(ctx); perr != nil {
				fmt.Fprintf(out, "sklp clean: space purge: %v\n", perr)
				rc = 1
			} else if len(reaped) > 0 {
				fmt.Fprintf(out, "torn down %d idle space(s): %s\n", len(reaped), strings.Join(reaped, ", "))
				if names := qualifiedVolumes(volumes, reaped); len(names) > 0 {
					fmt.Fprintf(out, "deleted %d volume(s): %s\n", len(names), strings.Join(names, ", "))
				}
			}
		} else {
			fmt.Fprintf(out, "sklp clean: space registry: %v\n", err)
			rc = 1
		}
	}

	if opts.dev {
		if err := spacenet.RemoveAllAsRoot(devstack.BuildCacheDir()); err != nil {
			fmt.Fprintf(out, "sklp clean: dev build cache: %v\n", err)
			rc = 1
		}
	}
	if opts.publish {
		busy, err := space.WipeBuildCache(plan.NativeImageCacheRoot(), spacenet.RemoveAllAsRoot)
		switch {
		case err != nil:
			fmt.Fprintf(out, "sklp clean: publish cache: %v\n", err)
			rc = 1
		case busy:
			fmt.Fprintln(out, "sklp clean: an image build is running, publish cache left as is")
		}
	}
	res, err := space.Clean(space.CleanOpts{Images: opts.images, Runners: opts.runners, CIToolcache: opts.ci})
	if err != nil {
		fmt.Fprintf(out, "sklp clean: %v\n", err)
		rc = 1
	}
	if len(res.VolumeErrors) > 0 {
		names := make([]string, 0, len(res.VolumeErrors))
		for n := range res.VolumeErrors {
			names = append(names, n)
		}
		sort.Strings(names)
		fmt.Fprintf(out, "sklp clean: could not remove %d volume(s) owned by a container uid: %s\n",
			len(names), strings.Join(names, ", "))
		rc = 1
	}
	fmt.Fprintln(out, "cleaned.")
	return rc
}

// idleSpaceNames previews what the spaces scope would tear down. It must apply the SAME
// liveness test as runcRegistry.Purge — running-or-created, not "has zero
// containers" — or the plan under-reports: a space whose only container is
// stopped counts as live to a container-count check but is purgeable to the
// registry, and the operator sees it vanish unannounced. Advisory only, since
// the registry re-checks at teardown.
func idleSpaceNames() []string {
	var out []string
	for _, s := range listSpaces() {
		if !spaceHasLiveContainer(s.Name) {
			out = append(out, s.Name)
		}
	}
	sort.Strings(out)
	return out
}

func spaceHasLiveContainer(name string) bool {
	containers, err := space.ListDeployContainers(name)
	if err != nil {
		return false
	}
	for _, c := range containers {
		if statusIsLive(c.Status) {
			return true
		}
	}
	return false
}

// statusIsLive mirrors runcRegistry.hasRunningContainer. Kept as its own
// function so a test pins the two together: they must agree or the plan lies.
func statusIsLive(status string) bool {
	return status == "running" || status == "created"
}

// printIdleSpacePlan names the spaces a purge would reap. Naming them matters:
// a bare "idle spaces are torn down" leaves the operator unable to tell whether
// the one space they care about is in the set.
func printIdleSpacePlan(out io.Writer, names []string) {
	if len(names) == 0 {
		fmt.Fprintln(out, "  IDLE SPACES: none (spaces with a running container are kept)")
		return
	}
	fmt.Fprintf(out, "  IDLE SPACES (%d, spaces with a running container are kept): %s\n",
		len(names), strings.Join(names, ", "))
}

func cleanCacheLabels(o cleanOpts) []string {
	var labels []string
	if o.runners {
		labels = append(labels, "runners")
		if space.HasLegacyRootfs() {
			labels = append(labels, "legacy rootfs")
		}
	}
	if o.ci {
		labels = append(labels, "ci-toolcache")
	}
	if o.dev {
		labels = append(labels, "dev build")
	}
	if o.publish {
		labels = append(labels, "publish (base images, steps, build caches)")
	}
	if o.images {
		labels = append(labels, "images")
	}
	return labels
}
