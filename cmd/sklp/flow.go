// flow.go implements `sklp flow {start,end}` — the feature lifecycle verb.
//
//	flow start <name>  opens branch feat/<name> in a dedicated worktree (or
//	                   in place with --branch), starting from --onto (main).
//	flow end           pushes the branch and opens its PR into --onto (main),
//	                   once the pipelines -ci names pass on this machine.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/lalternativefabrique/sklp/cmd/sklp/internal/flow"
	"github.com/lalternativefabrique/sklp/internal/cli"
	"github.com/lalternativefabrique/sklp/internal/layout"
	"github.com/lalternativefabrique/sklp/pipeline"
	"github.com/lalternativefabrique/sklp/pipeline/pipelineselect"
)

func flowCommand() cli.Command {
	ontoFlag := cli.Flag{Name: "onto", Type: cli.StringFlag, StringDefault: "main", Usage: "target ref the feature builds on / diffs against"}
	return cli.Command{
		Name:  "flow",
		Short: "Feature lifecycle: open a branch/worktree (start), diff vs target + run CI (end)",
		Sub: []cli.Command{
			{
				Name:        "start",
				Short:       "Open feat/<name> in a worktree (default, --worktree) or in place (--branch) from --onto",
				Positionals: []cli.Positional{{Name: "name", Required: true}},
				Flags: []cli.Flag{
					ontoFlag,
					{Name: "worktree", Type: cli.BoolFlag, Usage: "create a dedicated worktree (default; explicit opt-in)"},
					{Name: "branch", Type: cli.BoolFlag, Usage: "checkout in place instead of creating a dedicated worktree"},
				},
				Run: func(ctx context.Context, args cli.Args) int {
					return runFlowStart(args)
				},
			},
			{
				Name:  "end",
				Short: "Push the branch and open a PR into --onto, after the CIs -ci names pass here",
				Long: "Diff the current branch vs --onto, push it and open a PR.\n\n" +
					"-ci runs pipelines on this machine first and pushes only when they all\n" +
					"pass: -ci ci,secops runs those, -ci auto runs those whose scope the\n" +
					"diff touches. -skip leaves pipelines out of that selection.",
				Flags: []cli.Flag{
					ontoFlag,
					{Name: "ci", Type: cli.StringSliceFlag, Usage: "pipelines under .sklp/pipelines/ to run here before pushing, comma-separated; `auto` = by scope"},
					{Name: "skip", Type: cli.StringSliceFlag, Usage: "with -ci, leave these pipelines out (comma-separated), e.g. -skip secops"},
					{Name: "no-test", Type: cli.BoolFlag, Usage: "only show the diff and the pipelines -ci would run; push nothing"},
				},
				Run: func(ctx context.Context, args cli.Args) int {
					return runFlowEnd(args)
				},
			},
		},
	}
}

func runFlowStart(args cli.Args) int {
	pos := args.Positionals()
	if len(pos) == 0 {
		fmt.Fprintln(os.Stderr, "sklp flow start: a feature name is required")
		return 2
	}
	if args.Bool("worktree") && args.Bool("branch") {
		fmt.Fprintln(os.Stderr, "sklp flow start: --worktree and --branch are mutually exclusive")
		return 2
	}
	res, err := flow.Start(flow.StartOptions{
		Name:       pos[0],
		Onto:       args.String("onto"),
		BranchOnly: args.Bool("branch"),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "sklp flow start:", err)
		return 1
	}
	if res.Worktree != "" {
		fmt.Printf("created branch %s in worktree %s\n", res.Branch, res.Worktree)
		fmt.Printf("  cd %s\n", res.Worktree)
	} else {
		fmt.Printf("created and checked out branch %s\n", res.Branch)
	}
	return 0
}

// ciAuto as a -ci value selects the pipelines by the diff's scopes.
const ciAuto = "auto"

// flowEndSelection reads -ci and -skip. run is false when -ci is absent:
// flow end then pushes without running anything here.
func flowEndSelection(args cli.Args) (sel ciSelection, run bool, err error) {
	names := splitNames(args.StringSlice("ci"))
	skip := splitNames(args.StringSlice("skip"))
	if len(names) == 0 {
		if len(skip) > 0 {
			return ciSelection{}, false, errors.New("-skip needs -ci (e.g. -ci auto -skip secops)")
		}
		return ciSelection{}, false, nil
	}
	for _, n := range names {
		if n == ciAuto {
			if len(names) > 1 {
				return ciSelection{}, false, errors.New("-ci auto cannot be combined with pipeline names")
			}
			return ciSelection{Skip: skip}, true, nil
		}
	}
	return ciSelection{Only: names, Skip: skip}, true, nil
}

func runFlowEnd(args cli.Args) int {
	sel, runCI, err := flowEndSelection(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sklp flow end:", err)
		return 2
	}
	res, err := flow.End(flow.EndOptions{Onto: args.String("onto")})
	if err != nil {
		fmt.Fprintln(os.Stderr, "sklp flow end:", err)
		return 1
	}

	fmt.Printf("branch %s vs %s — %d file(s) changed\n", res.Branch, res.Onto, len(res.Changed))
	for _, f := range res.Changed {
		fmt.Printf("  %s\n", f)
	}
	if len(res.Changed) == 0 {
		fmt.Fprintf(os.Stderr, "nothing changed vs %s; skipping tests\n", res.Onto)
		return 0
	}
	dryRun := args.Bool("no-test")
	if runCI {
		if code := runLocalCI(res, sel, dryRun, "sklp flow end"); code != 0 {
			fmt.Fprintln(os.Stderr, "sklp flow end: CI failed, nothing pushed")
			return code
		}
	}
	if dryRun {
		return 0
	}
	return pushAndOpenPR(res)
}

func runCIHere(args cli.Args) int {
	res, err := flow.End(flow.EndOptions{Onto: args.String("onto")})
	if err != nil {
		fmt.Fprintln(os.Stderr, "sklp ci run:", err)
		return 1
	}
	fmt.Printf("branch %s vs %s — %d file(s) changed\n", res.Branch, res.Onto, len(res.Changed))
	if len(res.Changed) == 0 {
		fmt.Fprintf(os.Stderr, "nothing changed vs %s; nothing to run\n", res.Onto)
		return 0
	}
	return runLocalCI(res, ciSelectionFromArgs(args), args.Bool("dry-run"), "sklp ci run")
}

func ciSelectionFlags() []cli.Flag {
	return []cli.Flag{
		{Name: "pipeline", Type: cli.StringSliceFlag, Usage: "run exactly these pipelines under .sklp/pipelines/, whatever the diff (repeatable or comma-separated; empty = select by scope)"},
		{Name: "skip", Type: cli.StringSliceFlag, Usage: "leave these pipelines out of the run (repeatable or comma-separated), e.g. -skip secops"},
	}
}

// ciSelection is what the caller asked for: Only replaces the scope
// selection, Skip is taken out of whichever selection applies.
type ciSelection struct {
	Only []string
	Skip []string
}

func ciSelectionFromArgs(args cli.Args) ciSelection {
	return ciSelection{Only: splitNames(args.StringSlice("pipeline")), Skip: splitNames(args.StringSlice("skip"))}
}

func splitNames(values []string) []string {
	var names []string
	for _, v := range values {
		for _, n := range strings.Split(v, ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
	}
	return names
}

// choosePipelines resolves the pipelines to run and those -skip took out.
// A -skip naming no pipeline of the repository is not an error: one caller
// passes the same -skip to every repository, and some have no such pipeline.
func choosePipelines(pipelinesDir, branch string, changed []string, sel ciSelection) (run, skipped []pipelineselect.SelectedPipeline, err error) {
	var candidates []pipelineselect.SelectedPipeline
	if len(sel.Only) > 0 {
		for _, name := range sel.Only {
			path := filepath.Join(pipelinesDir, name+".yaml")
			if _, statErr := os.Stat(path); statErr != nil {
				return nil, nil, fmt.Errorf("pipeline %q not found at %s", name, path)
			}
			candidates = append(candidates, pipelineselect.SelectedPipeline{Name: name, Path: path})
		}
	} else {
		candidates, err = pipelineselect.SelectPipelines(pipelinesDir, branch, changed)
		if err != nil {
			return nil, nil, err
		}
	}
	for _, p := range candidates {
		if skipNamed(sel.Skip, p) {
			skipped = append(skipped, p)
		} else {
			run = append(run, p)
		}
	}
	return run, skipped, nil
}

func skipNamed(skip []string, p pipelineselect.SelectedPipeline) bool {
	file := strings.TrimSuffix(filepath.Base(p.Path), ".yaml")
	for _, s := range skip {
		if s == p.Name || s == file {
			return true
		}
	}
	return false
}

func pipelineNames(ps []pipelineselect.SelectedPipeline) string {
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

// runLocalCI runs the pipelines the diff selects on this machine and pushes
// nothing, so a change is checked before it leaves the laptop.
func runLocalCI(res flow.EndResult, sel ciSelection, dryRun bool, who string) int {
	pipelinesDir := layout.New(".").PipelinesDir()

	selected, skipped, err := choosePipelines(pipelinesDir, res.Branch, res.Changed, sel)
	if err != nil {
		fmt.Fprintln(os.Stderr, who+":", err)
		if len(sel.Only) > 0 {
			return 2
		}
		return 1
	}
	if len(skipped) > 0 {
		fmt.Printf("%d pipeline(s) skipped on request: %s\n", len(skipped), pipelineNames(skipped))
	}
	if len(selected) == 0 {
		if len(skipped) > 0 {
			fmt.Println("every selected pipeline was skipped; nothing to run")
			return 0
		}
		fmt.Println("no pipeline scope matches the diff; nothing to run")
		for _, f := range res.Changed {
			fmt.Printf("  %s\n", f)
		}
		return 0
	}

	fmt.Printf("%d pipeline(s) selected: %s\n", len(selected), pipelineNames(selected))
	if dryRun {
		return 0
	}

	var results []pipelineResult
	firstFail := 0
	// Same reason as `sklp run`: a pipeline spawns detached services whose only
	// reaper is the deferred teardown, so an unhandled SIGINT/SIGTERM would
	// strand them. Cancel instead of dying.
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	for _, p := range selected {
		fmt.Printf("running pipeline %q (base-ref %s)\n", p.Name, res.Onto)
		_, runErr := pipeline.ParseArgsAndRun(ctx, []string{
			"-task", p.Path, "-repo", ".", "-base-ref", res.Onto,
		})
		r := classifyRunErr(p.Name, runErr)
		if r.state == pipelineFailed {
			fmt.Fprintln(os.Stderr, who+":", runErr)
			if firstFail == 0 {
				firstFail = r.code
			}
		}
		results = append(results, r)
	}

	fmt.Println("CI summary:")
	for _, p := range skipped {
		fmt.Printf("  %-12s ⏭ skipped (-skip)\n", p.Name)
	}
	for _, r := range results {
		switch r.state {
		case pipelinePassed:
			fmt.Printf("  %-12s ✓\n", r.name)
		case pipelineSkipped:
			fmt.Printf("  %-12s ⏭ skipped (require)\n", r.name)
		default:
			fmt.Printf("  %-12s ✗ (exit %d)\n", r.name, r.code)
		}
	}
	if firstFail != 0 {
		return firstFail
	}
	return 0
}

// pushAndOpenPR publishes the branch and opens (or updates) its PR. CI is left
// to the PR: the webhook dispatches it to the CI node, and the run is followed
// in the UI rather than in this terminal.
func pushAndOpenPR(res flow.EndResult) int {
	fmt.Printf("pushing %s and syncing PR into %s\n", res.Branch, res.Onto)
	if err := flow.Push(res.Branch); err != nil {
		fmt.Fprintln(os.Stderr, "sklp flow end:", err)
		return 1
	}
	url, created, err := flow.OpenPR(res.Branch, res.Onto, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "sklp flow end:", err)
		return 1
	}
	if created {
		fmt.Printf("opened PR: %s\n", url)
	} else {
		fmt.Printf("updated existing PR: %s\n", url)
	}
	fmt.Println("CI runs on the PR — follow it in the Skalpai UI")
	return 0
}

// pipelineState is the aggregated outcome of one selected pipeline.
type pipelineState int

const (
	pipelinePassed pipelineState = iota
	pipelineFailed
	pipelineSkipped // require: violation — not allowed to run here, not a failure.
)

type pipelineResult struct {
	name  string
	state pipelineState
	code  int
}

// classifyRunErr maps a ParseArgsAndRun error to an aggregated result.
// A require: violation is a SKIP (must not fail flow end); any other
// non-nil error is a failure with a non-zero exit code.
func classifyRunErr(name string, runErr error) pipelineResult {
	if runErr == nil {
		return pipelineResult{name: name, state: pipelinePassed}
	}
	if errors.Is(runErr, pipeline.ErrRequireViolation) {
		return pipelineResult{name: name, state: pipelineSkipped}
	}
	code := pipeline.ExitCode(runErr)
	if code == 0 {
		code = 1 // a non-nil error always counts as a failure
	}
	return pipelineResult{name: name, state: pipelineFailed, code: code}
}
