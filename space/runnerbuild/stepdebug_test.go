package runnerbuild

import (
	"testing"
)

// The dump exists to diagnose which `go` a step selects, so it must reach the
// runc script too: instrumenting only one runner leaves the failing path
// blind, which is how the PATH ordering bug stayed invisible for so long.
func TestStepEnvDebugReachesTheRuncPlan(t *testing.T) {
	t.Setenv(StepEnvDebugVar, "1")
	if !(RuncStepRunner{}).stepPlan(nil).Debug {
		t.Fatal("the env dump never reached the step plan")
	}
}

func TestStepEnvDebugIsOffByDefault(t *testing.T) {
	t.Setenv(StepEnvDebugVar, "")

	if got := stepEnvDebugPrefix(); got != "" {
		t.Fatalf("the dump must stay out of normal runs, got %q", got)
	}
	if (RuncStepRunner{}).stepPlan(nil).Debug {
		t.Fatal("a normal run must not carry the dump")
	}
}
