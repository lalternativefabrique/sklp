package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/lalternativefabrique/sklp/internal/cli"
	"github.com/lalternativefabrique/sklp/pipeline"
)

func TestClassifyRunErr(t *testing.T) {
	t.Run("nil error passes", func(t *testing.T) {
		r := classifyRunErr("ci", nil)
		if r.state != pipelinePassed {
			t.Fatalf("want pipelinePassed, got %v", r.state)
		}
		if r.code != 0 {
			t.Fatalf("want code 0, got %d", r.code)
		}
	})

	t.Run("require violation skips", func(t *testing.T) {
		err := &pipeline.RequireViolationError{Message: "branch not allowed", Rule: pipeline.RequireRuleBranches}
		if !errors.Is(err, pipeline.ErrRequireViolation) {
			t.Fatal("precondition: RequireViolationError must wrap ErrRequireViolation")
		}
		r := classifyRunErr("sdk-publish", err)
		if r.state != pipelineSkipped {
			t.Fatalf("want pipelineSkipped, got %v", r.state)
		}
	})

	t.Run("wrapped require violation skips", func(t *testing.T) {
		err := fmt.Errorf("run failed: %w", pipeline.ErrRequireViolation)
		r := classifyRunErr("security-dast", err)
		if r.state != pipelineSkipped {
			t.Fatalf("want pipelineSkipped, got %v", r.state)
		}
	})

	t.Run("generic error fails with non-zero code", func(t *testing.T) {
		r := classifyRunErr("ci", errors.New("boom"))
		if r.state != pipelineFailed {
			t.Fatalf("want pipelineFailed, got %v", r.state)
		}
		if r.code == 0 {
			t.Fatalf("want non-zero code, got %d", r.code)
		}
	})
}

func flowEndCommand(t *testing.T) cli.Command {
	t.Helper()
	for _, sub := range flowCommand().Sub {
		if sub.Name == "end" {
			return sub
		}
	}
	t.Fatal("flow end is missing")
	return cli.Command{}
}

func TestFlowEndFlagSurface(t *testing.T) {
	got := map[string]bool{}
	for _, f := range flowEndCommand(t).Flags {
		got[f.Name] = true
		for _, a := range f.Aliases {
			got[a] = true
		}
	}
	for _, gone := range []string{"pr", "local", "test", "pipeline"} {
		if got[gone] {
			t.Errorf("--%s must be gone: -ci chooses what flow end runs before it pushes", gone)
		}
	}
	for _, want := range []string{"onto", "ci", "skip", "no-test"} {
		if !got[want] {
			t.Errorf("--%s is missing", want)
		}
	}
}

func TestFlowEndSelection(t *testing.T) {
	cases := []struct {
		name    string
		argv    []string
		want    ciSelection
		wantRun bool
		wantErr bool
	}{
		{name: "no -ci pushes without CI"},
		{name: "names", argv: []string{"-ci", "ci,secops"}, want: ciSelection{Only: []string{"ci", "secops"}}, wantRun: true},
		{name: "names and skip", argv: []string{"-ci", "ci, secops", "-skip", "secops"}, want: ciSelection{Only: []string{"ci", "secops"}, Skip: []string{"secops"}}, wantRun: true},
		{name: "auto", argv: []string{"-ci", "auto", "-skip", "secops,dast"}, want: ciSelection{Skip: []string{"secops", "dast"}}, wantRun: true},
		{name: "auto with names", argv: []string{"-ci", "auto,ci"}, wantErr: true},
		{name: "skip without ci", argv: []string{"-skip", "secops"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, err := cli.ParseLeaf(flowEndCommand(t), tc.argv)
			if err != nil {
				t.Fatal(err)
			}
			sel, run, err := flowEndSelection(args)
			if tc.wantErr {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if run != tc.wantRun || fmt.Sprint(sel) != fmt.Sprint(tc.want) {
				t.Errorf("got %v run=%v, want %v run=%v", sel, run, tc.want, tc.wantRun)
			}
		})
	}
}

func TestFlowEndRefusesLocal(t *testing.T) {
	if _, err := cli.ParseLeaf(flowEndCommand(t), []string{"--local"}); err == nil {
		t.Error("flow end --local must be refused")
	}
}

// kaiin and older scripts call `sklp ci local`: the alias must survive the rename.
func TestCIRunRunsTheBranchPipelinesHere(t *testing.T) {
	var runCmd *cli.Command
	for i, sub := range ciCommand().Sub {
		if sub.Name == "run" {
			runCmd = &ciCommand().Sub[i]
		}
	}
	if runCmd == nil {
		t.Fatal("sklp ci run is missing")
	}
	if len(runCmd.Aliases) == 0 || runCmd.Aliases[0] != "local" {
		t.Errorf("sklp ci run must keep the `local` alias, got %v", runCmd.Aliases)
	}
	got := map[string]bool{}
	for _, f := range runCmd.Flags {
		got[f.Name] = true
	}
	for _, want := range []string{"onto", "pipeline", "skip", "dry-run"} {
		if !got[want] {
			t.Errorf("--%s is missing", want)
		}
	}
}

func writeCIPipeline(t *testing.T, dir, file, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file+".yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestChoosePipelines(t *testing.T) {
	dir := t.TempDir()
	writeCIPipeline(t, dir, "ci", "version: 1\nkind: pipeline\nname: ci\nscopes:\n  core: [\"apps/**\"]\nsteps:\n  - name: t\n    run: \"true\"\n")
	writeCIPipeline(t, dir, "secops", "version: 1\nkind: pipeline\nname: secops\nscopes:\n  all: [\"**\"]\nsteps:\n  - name: t\n    run: \"true\"\n")
	writeCIPipeline(t, dir, "ci-web", "version: 1\nkind: pipeline\nname: web\nscopes:\n  web: [\"web/**\"]\nsteps:\n  - name: t\n    run: \"true\"\n")
	changed := []string{"apps/a.go", "web/x.ts"}

	cases := []struct {
		name        string
		sel         ciSelection
		wantRun     string
		wantSkipped string
		wantErr     bool
	}{
		{name: "scope selection", wantRun: "ci, secops, web"},
		{name: "skip by name", sel: ciSelection{Skip: []string{"secops"}}, wantRun: "ci, web", wantSkipped: "secops"},
		{name: "skip by file name", sel: ciSelection{Skip: []string{"ci-web"}}, wantRun: "ci, secops", wantSkipped: "web"},
		{name: "skip a pipeline the repo lacks", sel: ciSelection{Skip: []string{"dast"}}, wantRun: "ci, secops, web"},
		{name: "only", sel: ciSelection{Only: []string{"secops"}}, wantRun: "secops"},
		{name: "only then skip", sel: ciSelection{Only: []string{"ci", "secops"}, Skip: []string{"secops"}}, wantRun: "ci", wantSkipped: "secops"},
		{name: "only unknown", sel: ciSelection{Only: []string{"nope"}}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run, skipped, err := choosePipelines(dir, "feat/x", changed, tc.sel)
			if tc.wantErr {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := pipelineNames(run); got != tc.wantRun {
				t.Errorf("run = %q, want %q", got, tc.wantRun)
			}
			if got := pipelineNames(skipped); got != tc.wantSkipped {
				t.Errorf("skipped = %q, want %q", got, tc.wantSkipped)
			}
		})
	}
}

func TestSplitNames(t *testing.T) {
	got := splitNames([]string{"secops, dast", "", "ci"})
	if want := []string{"secops", "dast", "ci"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
