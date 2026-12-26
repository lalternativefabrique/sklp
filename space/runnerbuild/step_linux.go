package runnerbuild

import (
	"context"
	"strings"
)

// Step is one RUN: Argv runs as its own process, as User (a Dockerfile USER
// value, root when empty), from Dir ("/" when empty).
type Step struct {
	Argv []string `json:"argv"`
	User string   `json:"user,omitempty"`
	Dir  string   `json:"dir,omitempty"`
}

// StepsExecutor is a StepRunner that runs structured steps: each RUN its own
// process, its own user, no shell between them.
type StepsExecutor interface {
	ExecSteps(ctx context.Context, rootfsDir string, steps []Step) error
}

var defaultShell = []string{"/bin/sh", "-c"}

// ShellSteps turns script lines into steps, one shell each.
func ShellSteps(runs []string) []Step {
	steps := make([]Step, len(runs))
	for i, run := range runs {
		steps[i] = Step{Argv: append(append([]string{}, defaultShell...), run)}
	}
	return steps
}

// ExecSteps runs steps on r, structured when r supports it. A runner that only
// takes script lines gets each step as one line run under its own shell, which
// cannot switch user.
func ExecSteps(ctx context.Context, r StepRunner, rootfsDir string, steps []Step) error {
	if se, ok := r.(StepsExecutor); ok {
		return se.ExecSteps(ctx, rootfsDir, steps)
	}
	return r.Exec(ctx, rootfsDir, StepLines(steps))
}

// StepLines renders steps as shell lines: `cd <dir> && <command>`, the
// command left as is when the step runs under the default shell.
func StepLines(steps []Step) []string {
	lines := make([]string, len(steps))
	for i, s := range steps {
		dir := s.Dir
		if dir == "" {
			dir = "/"
		}
		lines[i] = "cd " + shellSingleQuote(dir) + " && " + stepCommand(s.Argv)
	}
	return lines
}

func stepCommand(argv []string) string {
	if len(argv) == 3 && argv[0] == defaultShell[0] && argv[1] == defaultShell[1] {
		return argv[2]
	}
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = shellSingleQuote(a)
	}
	return strings.Join(q, " ")
}
