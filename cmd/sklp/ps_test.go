package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/lalternativefabrique/sklp/pipeline/runrec"
)

func TestPsShowsAPublishWithItsStep(t *testing.T) {
	now := time.Now()
	var out bytes.Buffer
	printRuns(&out, []runrec.Record{{ID: "20261217-100000-42", Task: "publish", Repo: "/code/shop", Step: "build web", Started: now.Add(-90 * time.Second)}}, now)
	for _, want := range []string{"publish", "shop", "build web", "1m30s"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestPickRunByTaskOrIDPrefix(t *testing.T) {
	runs := []runrec.Record{{ID: "a1", Task: "publish"}, {ID: "b2", Task: "ci"}, {ID: "b3", Task: "ci"}}
	if r, err := pickRun(runs, "publish"); err != nil || r.ID != "a1" {
		t.Fatalf("by task: %+v %v", r, err)
	}
	if _, err := pickRun(runs, "ci"); err == nil {
		t.Fatal("two ci runs: the id must be asked for")
	}
	if r, err := pickRun(runs, "b3"); err != nil || r.Task != "ci" {
		t.Fatalf("by id: %+v %v", r, err)
	}
}
