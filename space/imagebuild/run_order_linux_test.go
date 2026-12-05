//go:build linux

package imagebuild

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

type execObservation struct {
	runs       []string
	env        []string
	workdirSet bool
}

type observingRunner struct {
	rootfs  string
	watched string
	env     []string
	seen    *[]execObservation
}

func (r observingRunner) Exec(_ context.Context, _ string, runs []string) error {
	_, err := os.Stat(filepath.Join(r.rootfs, r.watched))
	*r.seen = append(*r.seen, execObservation{runs: runs, env: r.env, workdirSet: err == nil})
	return nil
}

func (r observingRunner) WithStage(imageEnv []string, _ []runnerbuild.CacheMount) runnerbuild.StepRunner {
	r.env = imageEnv
	return r
}

func observeStage(t *testing.T, dockerfile, watched string) []execObservation {
	t.Helper()
	df, err := parse.Parse(dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	rootfs := t.TempDir()
	var seen []execObservation
	res := Result{Rootfs: rootfs}
	steps := observingRunner{rootfs: rootfs, watched: watched, seen: &seen}
	if err := runStage(context.Background(), df, []string{rootfs}, 0, rootfs, Options{}, steps, nil, nil, &res); err != nil {
		t.Fatalf("runStage: %v", err)
	}
	return seen
}

func TestRunStage_WorkdirIsCreatedAfterTheRunsBeforeIt(t *testing.T) {
	seen := observeStage(t, "FROM scratch\nWORKDIR /src\nRUN mix phx.new app\nWORKDIR /src/app\nRUN mix release\n", "src/app")
	if len(seen) != 2 {
		t.Fatalf("want the RUN before WORKDIR and the one after it in separate batches, got %d: %+v", len(seen), seen)
	}
	if seen[0].workdirSet {
		t.Error("/src/app existed while `mix phx.new app` ran: WORKDIR was applied before the RUN that precedes it")
	}
	if !seen[1].workdirSet {
		t.Error("/src/app missing for the RUN after WORKDIR")
	}
}

func TestRunStage_EnvIsNotVisibleToEarlierRuns(t *testing.T) {
	seen := observeStage(t, "FROM scratch\nRUN echo before\nENV LATE=1\nRUN echo after\n", "nothing")
	if len(seen) != 2 {
		t.Fatalf("want 2 batches, got %d", len(seen))
	}
	for _, e := range seen[0].env {
		if e == "LATE=1" {
			t.Errorf("a RUN saw an ENV declared after it: %v", seen[0].env)
		}
	}
	found := false
	for _, e := range seen[1].env {
		found = found || e == "LATE=1"
	}
	if !found {
		t.Errorf("the RUN after ENV lacks LATE=1: %v", seen[1].env)
	}
}

func TestRunStage_ConsecutiveRunsStillShareOneBatch(t *testing.T) {
	seen := observeStage(t, "FROM scratch\nRUN a\nRUN b\nRUN c\n", "nothing")
	if len(seen) != 1 || len(seen[0].runs) != 3 {
		t.Fatalf("want one batch of 3 RUNs, got %+v", seen)
	}
}
