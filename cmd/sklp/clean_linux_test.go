package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCleanNeedsConfirm(t *testing.T) {
	cases := []struct {
		name string
		opts cleanOpts
		want bool
	}{
		{"caches are rebuildable", cleanOpts{runners: true, ci: true, dev: true, publish: true, images: true}, false},
		{"spaces destroy their data", cleanOpts{spaces: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.opts.needsConfirm(); got != tc.want {
				t.Errorf("needsConfirm() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseCleanScopes(t *testing.T) {
	o, err := parseCleanScopes(nil)
	if err != nil || !o.none() {
		t.Fatalf("no scope must select nothing: %+v %v", o, err)
	}
	o, err = parseCleanScopes([]string{"all"})
	if err != nil || !o.runners || !o.ci || !o.dev || !o.publish || !o.images || o.spaces {
		t.Errorf("all must be every cache and never spaces: %+v %v", o, err)
	}
	o, err = parseCleanScopes([]string{"runners", "dev"})
	if err != nil || !o.runners || !o.dev || o.ci || o.publish || o.images {
		t.Errorf("scopes must combine without widening: %+v %v", o, err)
	}
	for _, old := range []string{"--deep", "build"} {
		if _, err := parseCleanScopes([]string{old}); err == nil {
			t.Errorf("scope %q must be refused", old)
		}
	}
	if _, err := parseCleanScopes([]string{"--deep"}); err == nil {
		t.Error("an unknown scope must be refused")
	}
}

func TestCleanCacheLabels(t *testing.T) {
	runners := strings.Join(cleanCacheLabels(cleanOpts{runners: true}), ", ")
	if strings.Contains(runners, "ci-toolcache") {
		t.Errorf("runners must keep the CI tool cache: %s", runners)
	}
	ci := strings.Join(cleanCacheLabels(cleanOpts{ci: true}), ", ")
	if ci != "ci-toolcache" {
		t.Errorf("ci must announce the CI tool cache only: %s", ci)
	}
	withImages := strings.Join(cleanCacheLabels(cleanOpts{images: true}), ", ")
	if withImages != "images" {
		t.Errorf("images must announce the runtime images only, never publish or volumes: %s", withImages)
	}
	if dev := strings.Join(cleanCacheLabels(cleanOpts{dev: true}), ", "); strings.Contains(dev, "publish") {
		t.Errorf("dev must not reach the publish cache: %s", dev)
	}
}

// A dry run must render a plan and stop before any removal, so it stays the
// safe way to inspect a reap that SIGKILLs processes of vanished spaces.
func TestRunClean_DryRunDeletesNothing(t *testing.T) {
	var out bytes.Buffer
	if rc := runClean(&out, strings.NewReader(""), cleanOpts{runners: true, dryRun: true}); rc != 0 {
		t.Fatalf("dry run rc=%d out=%s", rc, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "sklp clean — plan:") {
		t.Errorf("missing plan header: %s", got)
	}
	if !strings.Contains(got, "Nothing deleted (--dry-run)") {
		t.Errorf("missing dry-run notice: %s", got)
	}
	if strings.Contains(got, "cleaned.") {
		t.Errorf("dry run must not report a completed clean: %s", got)
	}
}

// An empty answer at the prompt aborts: a bare Enter must never destroy volumes.
func TestRunClean_ConfirmDefaultsToAbort(t *testing.T) {
	var out bytes.Buffer
	if rc := runClean(&out, strings.NewReader("\n"), cleanOpts{spaces: true}); rc != 0 {
		t.Fatalf("aborted run rc=%d out=%s", rc, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "aborted.") {
		t.Errorf("expected abort on empty answer: %s", got)
	}
	if strings.Contains(got, "cleaned.") {
		t.Errorf("abort must not proceed to the clean: %s", got)
	}
}

// The plan's liveness test must stay identical to runcRegistry.Purge's: a space
// whose only container is stopped IS purgeable. A container-count check would
// omit it from the plan and then delete it anyway — the exact mismatch that let
// a 5-space plan tear down 6.
func TestSpaceLivenessMatchesPurgeCriterion(t *testing.T) {
	cases := []struct {
		status string
		live   bool
	}{
		{"running", true},
		{"created", true},
		{"stopped", false},
		{"paused", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			if got := statusIsLive(tc.status); got != tc.live {
				t.Errorf("statusIsLive(%q) = %v, want %v", tc.status, got, tc.live)
			}
		})
	}
}

func TestCleanLightIsItsOwnScope(t *testing.T) {
	o, err := parseCleanScopes([]string{"light"})
	if err != nil || !o.light || !o.none() {
		t.Fatalf("light = %+v (%v): it must select the low-impact pass and no wiping scope", o, err)
	}
	if o, _ := parseCleanScopes([]string{"all"}); o.light {
		t.Fatal("all wipes systems; it must not be confused with light")
	}
}
