package repofacts

import (
	"reflect"
	"strings"
	"testing"
)

func TestTaskRunnersAreReadWithTheirTargets(t *testing.T) {
	dir := mkRepo(t, map[string]string{
		"Makefile":       "test:\n\tgo test ./...\n",
		"justfile":       "set dotenv-load\nalias t := test\n\n# run it\n[group('dev')]\ndev port='8080':\n  go run . {{port}}\n@lint:\n  golangci-lint run\n_private:\n  true\nversion := \"1\"\n",
		"Taskfile.yml":   "version: '3'\ntasks:\n  build:\n    cmds: [go build]\n  test:\n    cmds: [go test]\n",
		"mise.toml":      "[tools]\ngo = \"1.24\"\n[tasks]\nfmt = \"gofmt -w .\"\n[tasks.test]\nrun = \"go test\"\n[tasks.\"db:up\"]\nrun = \"x\"\n",
		"turbo.json":     `{"tasks":{"build":{},"web#test":{},"lint":{}}}`,
		"nx.json":        `{"targetDefaults":{"test":{}}}`,
		"deno.jsonc":     "{\n  // tasks\n  \"tasks\": {\"dev\": \"deno run -A main.ts\", \"test\": \"deno test\"}\n}\n",
		"package.json":   `{"name":"root"}`,
		"pnpm-lock.yaml": "lockfileVersion: '9.0'\n",
	})
	f, err := Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, r := range f.TaskRunners {
		got[r.Tool] = r.Targets
	}
	want := map[string][]string{
		"make":       {"test"},
		"just":       {"dev", "lint"},
		"task":       {"build", "test"},
		"mise":       {"fmt", "test", "db:up"},
		"turbo:pnpm": {"build", "lint", "test"},
		"nx:pnpm":    {"test"},
		"deno":       {"dev", "test"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("runners:\n got %v\nwant %v", got, want)
	}
	if f.TaskRunners[0].Tool != "make" {
		t.Errorf("the Makefile must come first, got %s", f.TaskRunners[0].Tool)
	}
}

func TestRunnerCommands(t *testing.T) {
	for tool, want := range map[string]string{
		"make":       "make test",
		"just":       "just test",
		"task":       "task test",
		"mise":       "mise run test",
		"deno":       "deno task test",
		"turbo:pnpm": "pnpm exec turbo run test",
		"turbo:npm":  "npx turbo run test",
		"nx:bun":     "bunx nx run-many -t test",
	} {
		if got := (TaskRunnerFacts{Tool: tool}).Command("test"); got != want {
			t.Errorf("%s: got %q, want %q", tool, got, want)
		}
	}
}

func TestCIConfigReusesTheRepoTargetsOverConventions(t *testing.T) {
	dir := mkRepo(t, map[string]string{
		"go.mod":   "module example.com/x\n\ngo 1.24\n",
		"main.go":  "package main\nfunc main() {}\n",
		"Makefile": ".PHONY: test lint build\nbuild:\n\tgo build\nlint:\n\tgolangci-lint run\ntest:\n\tgo test ./...\n",
	})
	f, err := Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	out, notes := CIConfig(f)
	for _, w := range []string{"- name: lint\n    run: make lint", "- name: test\n    run: make test"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "go test ./...") || strings.Contains(out, "make build") {
		t.Errorf("conventional steps or non-CI targets leaked in:\n%s", out)
	}
	if strings.Index(out, "make lint") > strings.Index(out, "make test") {
		t.Errorf("lint should run before test:\n%s", out)
	}
	if !strings.Contains(strings.Join(notes, " "), "Makefile") {
		t.Errorf("notes should name the Makefile: %v", notes)
	}
}

func TestCIConfigPrefersACITarget(t *testing.T) {
	dir := mkRepo(t, map[string]string{
		"justfile": "ci: lint test\nlint:\n  ruff check\ntest:\n  pytest\n",
	})
	f, _ := Scan(dir)
	out, notes := CIConfig(f)
	if !strings.Contains(out, "run: just ci") || strings.Contains(out, "just test") {
		t.Errorf("expected the single ci recipe:\n%s", out)
	}
	if !strings.Contains(out, `just: "1"`) {
		t.Errorf("just should be in the toolchain:\n%s\nnotes: %v", out, notes)
	}
}

func TestCIConfigFallsBackWhenNoRunnerHasCITargets(t *testing.T) {
	dir := mkRepo(t, map[string]string{
		"go.mod":   "module example.com/x\n\ngo 1.24\n",
		"Makefile": "build:\n\tgo build\n",
	})
	f, _ := Scan(dir)
	out, _ := CIConfig(f)
	if !strings.Contains(out, "go test ./...") {
		t.Errorf("expected the conventional Go step:\n%s", out)
	}
}

func TestCIConfigDenoProject(t *testing.T) {
	dir := mkRepo(t, map[string]string{"deno.json": `{"imports":{}}`})
	f, _ := Scan(dir)
	out, _ := CIConfig(f)
	for _, w := range []string{`deno: "latest"`, "tools: [deno]", "deno test"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q:\n%s", w, out)
		}
	}
}

func TestDevConfigRunsProcfileDevProcesses(t *testing.T) {
	dir := mkRepo(t, map[string]string{
		"Gemfile":      "source 'https://rubygems.org'\n",
		"Procfile":     "web: bundle exec puma\n",
		"Procfile.dev": "# dev\nweb: bin/rails server -b 0.0.0.0\ncss: bin/rails tailwindcss:watch\n",
		"Makefile":     "dev:\n\tbin/dev\n",
	})
	out, _ := DevConfig(dir)
	for _, w := range []string{"  web:\n    run: bin/rails server -b 0.0.0.0", "  css:\n    run: bin/rails tailwindcss:watch"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "procfile-infra") || strings.Contains(out, "make dev") {
		t.Errorf("Procfile.dev must replace the Procfile wrapper and the make target:\n%s", out)
	}
}

func TestDevConfigRunsTheRunnerDevTarget(t *testing.T) {
	dir := mkRepo(t, map[string]string{
		"go.mod":   "module example.com/x\n\ngo 1.24\n",
		"main.go":  "package main\nfunc main() {}\n",
		"Makefile": "run:\n\tgo run .\ndev:\n\tair\n",
	})
	out, _ := DevConfig(dir)
	if !strings.Contains(out, "  app:\n    run: make dev") {
		t.Errorf("expected make dev as the app service:\n%s", out)
	}
	if strings.Contains(out, "8080") {
		t.Errorf("the guessed Go service should give way to the repo's own target:\n%s", out)
	}
}

func TestRunnerPackagesAddMakeForAMakefile(t *testing.T) {
	f := &RepoFacts{Makefile: &MakefileFacts{Path: "Makefile"}}
	if got := runnerPackages(f); !reflect.DeepEqual(got, []string{"git", "ca-certificates", "make"}) {
		t.Errorf("got %v", got)
	}
}

func TestMiseTasksRunTheirOwnCommandWithTheDeclaredToolchain(t *testing.T) {
	dir := mkRepo(t, map[string]string{
		"pyproject.toml": "[project]\nname = \"x\"\n",
		"mise.toml":      "[tools]\npython = \"3.12\"\n\n[tasks]\nlint = 'ruff check'\n\n[tasks.test]\nrun = \"python -m unittest\"\n\n[tasks.dev]\nrun = [\"a\", \"b\"]\n",
	})
	f, _ := Scan(dir)
	out, _ := CIConfig(f)
	for _, w := range []string{`python: "3.12"`, "run: ruff check", "run: python -m unittest"} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q:\n%s", w, out)
		}
	}
	if strings.Contains(out, "mise run") {
		t.Errorf("mise is not installed in the runner, its commands must be inlined:\n%s", out)
	}
	dev, _ := DevConfig(dir)
	if !strings.Contains(dev, "run: mise run dev") {
		t.Errorf("a multi-command task keeps mise run:\n%s", dev)
	}
}

func TestToolVersionsFileFillsMissingVersions(t *testing.T) {
	dir := mkRepo(t, map[string]string{
		"go.mod":         "module x\n",
		".tool-versions": "golang 1.25.3\nnodejs 22.1.0\n",
		"package.json":   `{"scripts":{"test":"node --test"}}`,
	})
	f, _ := Scan(dir)
	out, _ := CIConfig(f)
	for _, w := range []string{`go: "1.25.3"`, `node: "22.1.0"`} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q:\n%s", w, out)
		}
	}
}

func TestNpmProjectGetsNodeWithoutAnNpmTool(t *testing.T) {
	dir := mkRepo(t, map[string]string{"package.json": `{"scripts":{"test":"node --test"}}`})
	f, _ := Scan(dir)
	out, _ := CIConfig(f)
	if !strings.Contains(out, `node: "lts"`) || !strings.Contains(out, "tools: [node]\n") {
		t.Errorf("expected node lts and a node-only step:\n%s", out)
	}
}

func TestGoVersionIsInstallable(t *testing.T) {
	for mod, want := range map[string]string{
		"module x\n\ngo 1.26\n":                        `go: "1.26.0"`,
		"module x\n\ngo 1.26.3\n":                      `go: "1.26.3"`,
		"module x\n\ngo 1.26\n\ntoolchain go1.26.11\n": `go: "1.26.11"`,
	} {
		f, _ := Scan(mkRepo(t, map[string]string{"go.mod": mod}))
		if out, _ := CIConfig(f); !strings.Contains(out, want) {
			t.Errorf("%q: missing %s:\n%s", mod, want, out)
		}
	}
}
