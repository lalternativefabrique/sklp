// Package imagebuild is a small, daemonless Dockerfile builder for the
// project's APPLICATION images (multi-stage, COPY, COPY --from, secrets) — the
// "world 2" that the runner-image builder (runnerimage) deliberately excludes.
//
// It is NOT a general Docker/BuildKit reimplementation. It supports exactly the
// instruction set real project Dockerfiles use (measured across acme/skalpai/
// bakery) plus what public Dockerfiles need most: FROM..AS, FROM scratch, RUN,
// RUN --mount=type=secret|cache, heredocs, COPY, COPY --from=<stage|image>, ADD,
// ENV, WORKDIR, USER, EXPOSE, ENTRYPOINT, CMD, SHELL, ARG, LABEL, HEALTHCHECK,
// VOLUME, STOPSIGNAL, ONBUILD (recorded, never run). Anything else fails loudly.
//
// The novel part is that multi-stage + COPY --from is cheap here: every stage
// is just a rootfs DIRECTORY on disk that we own (built via runtime.PrepareImage
// + the same copy+RUN machinery as the runner image). COPY --from=build is then
// a plain directory copy between two rootfs we control — no snapshot graph, no
// daemon. BuildKit builds a cathedral of snapshots for this; we copy two paths.
package imagebuild

import (
	"fmt"
	"regexp"
	"strings"
)

// Op is a parsed Dockerfile instruction kind.
type Op string

const (
	OpFrom       Op = "FROM"
	OpRun        Op = "RUN"
	OpCopy       Op = "COPY"
	OpEnv        Op = "ENV"
	OpArg        Op = "ARG"
	OpWorkdir    Op = "WORKDIR"
	OpUser       Op = "USER"
	OpExpose     Op = "EXPOSE"
	OpEntrypoint Op = "ENTRYPOINT"
	OpCmd        Op = "CMD"
	OpLabel      Op = "LABEL"
	OpHealth     Op = "HEALTHCHECK"
	OpAdd        Op = "ADD"
	OpShell      Op = "SHELL"
	OpVolume     Op = "VOLUME"
	OpStopSignal Op = "STOPSIGNAL"
	OpOnbuild    Op = "ONBUILD"
)

// Instruction is one logical Dockerfile instruction (line continuations already
// joined). Fields are populated per Op; see each builder consumer.
type Instruction struct {
	Op   Op
	Args string // raw argument text after the op keyword (continuations joined)
	Line int    // 1-based source line of the instruction's first line
	// Heredocs are the `<<NAME` bodies of a RUN, COPY or ADD, in marker order.
	Heredocs []Heredoc
}

// Heredoc is one `<<[-]NAME` body. Expand is false when the marker quoted its
// name, which turns build-arg expansion off, as in a shell.
type Heredoc struct {
	Name   string
	Body   string
	Expand bool
}

// Stage is one FROM block: its base image, optional name (FROM x AS name), and
// the ordered instructions that build on it. A COPY --from references a stage by
// name or by index.
type Stage struct {
	Name         string        // "" if the FROM had no `AS <name>`
	BaseImage    string        // the FROM argument (an image ref or a prior stage name)
	BaseStageRef string        // set when BaseImage names a PRIOR stage (FROM build)
	Index        int           // 0-based position in the file
	Instructions []Instruction // everything between this FROM and the next (RUN/COPY/ENV/…)
}

// Dockerfile is the parsed, multi-stage program: the ordered stages. The last
// stage is the build target.
type Dockerfile struct {
	// GlobalArgs are ARG declarations BEFORE the first FROM (Docker's build-arg
	// scope). They are usable in FROM lines and, inside a stage, only after an
	// in-stage `ARG NAME` redeclaration — standard Docker semantics.
	GlobalArgs []Instruction
	Stages     []Stage
}

// Target returns the final stage (the build output).
func (d *Dockerfile) Target() *Stage {
	if len(d.Stages) == 0 {
		return nil
	}
	return &d.Stages[len(d.Stages)-1]
}

// stageByName resolves a COPY --from=<ref> target: <ref> is a stage name or a
// numeric index. Returns the stage and true, or false if unresolved.
func (d *Dockerfile) stageByName(ref string) (*Stage, bool) {
	for i := range d.Stages {
		if d.Stages[i].Name == ref {
			return &d.Stages[i], true
		}
	}
	// Numeric index form (COPY --from=0).
	var idx int
	if _, err := fmt.Sscanf(ref, "%d", &idx); err == nil && idx >= 0 && idx < len(d.Stages) {
		return &d.Stages[idx], true
	}
	return nil, false
}

// supportedOps is the instruction set this builder implements. Anything else is
// rejected at parse time so an unsupported Dockerfile fails loudly rather than
// producing a silently-wrong image.
var supportedOps = map[Op]bool{
	OpFrom: true, OpRun: true, OpCopy: true, OpEnv: true, OpArg: true,
	OpWorkdir: true, OpUser: true, OpExpose: true, OpEntrypoint: true, OpCmd: true,
	OpLabel: true, OpHealth: true, OpAdd: true, OpShell: true,
	OpVolume: true, OpStopSignal: true, OpOnbuild: true,
}

// Parse reads a Dockerfile into ordered Stages. It joins backslash line
// continuations, skips comments/blank lines, and groups instructions under
// their FROM. It rejects unknown instructions and a file that does not start
// with FROM.
func Parse(dockerfile string) (*Dockerfile, error) {
	lines, starts, heredocs, err := joinContinuations(dockerfile)
	if err != nil {
		return nil, err
	}

	df := &Dockerfile{}
	var cur *Stage
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		opTok, rest, _ := strings.Cut(trimmed, " ")
		op := Op(strings.ToUpper(opTok))
		rest = strings.TrimSpace(rest)
		srcLine := starts[i]

		if !supportedOps[op] {
			return nil, fmt.Errorf("line %d: unsupported instruction %q — imagebuild handles FROM/RUN/COPY/ADD/ENV/ARG/WORKDIR/USER/EXPOSE/ENTRYPOINT/CMD/SHELL/LABEL/HEALTHCHECK/VOLUME/STOPSIGNAL/ONBUILD only", srcLine, opTok)
		}

		if op == OpFrom {
			st := parseFrom(rest, len(df.Stages))
			df.Stages = append(df.Stages, st)
			cur = &df.Stages[len(df.Stages)-1]
			continue
		}
		// ARG before the first FROM is a global build-arg declaration: it is
		// usable in FROM lines and becomes visible in a stage only after an
		// in-stage `ARG NAME` redeclaration (Docker semantics). Any OTHER
		// instruction before a FROM is an error.
		if cur == nil {
			if op == OpArg {
				df.GlobalArgs = append(df.GlobalArgs, Instruction{Op: op, Args: rest, Line: srcLine})
				continue
			}
			return nil, fmt.Errorf("line %d: %s before any FROM", srcLine, op)
		}
		cur.Instructions = append(cur.Instructions, Instruction{Op: op, Args: rest, Line: srcLine, Heredocs: heredocs[i]})
	}

	if len(df.Stages) == 0 {
		return nil, fmt.Errorf("Dockerfile must contain at least one FROM")
	}
	resolveStageBases(df)
	return df, nil
}

// parseFrom parses `FROM <image> [AS <name>]` into a Stage.
func parseFrom(rest string, index int) Stage {
	st := Stage{Index: index}
	fields := strings.Fields(rest)
	if len(fields) >= 3 && strings.EqualFold(fields[1], "AS") {
		st.BaseImage = fields[0]
		st.Name = fields[2]
	} else if len(fields) >= 1 {
		st.BaseImage = fields[0]
	}
	return st
}

// resolveStageBases marks a stage whose FROM names a PRIOR stage (FROM build)
// rather than an image ref, so the builder layers it on that stage's rootfs
// instead of pulling.
func resolveStageBases(df *Dockerfile) {
	names := map[string]bool{}
	for _, s := range df.Stages {
		if s.Name != "" {
			names[s.Name] = true
		}
	}
	for i := range df.Stages {
		if names[df.Stages[i].BaseImage] {
			df.Stages[i].BaseStageRef = df.Stages[i].BaseImage
		}
	}
}

// joinContinuations merges backslash-continued lines into single logical lines,
// returning the logical lines and, for each, the 1-based source line where it
// began (for error messages). A RUN, COPY or ADD line that opens heredocs takes
// the following raw lines as their bodies.
func joinContinuations(dockerfile string) (lines []string, starts []int, heredocs [][]Heredoc, err error) {
	raw := strings.Split(dockerfile, "\n")
	i := 0
	for i < len(raw) {
		start := i + 1
		cur := strings.TrimRight(raw[i], "\r")
		for strings.HasSuffix(strings.TrimRight(cur, " \t"), "\\") {
			cur = strings.TrimRight(strings.TrimRight(cur, " \t"), "\\")
			i++
			if i >= len(raw) {
				break
			}
			cur += " " + strings.TrimRight(raw[i], "\r")
		}
		i++
		var docs []Heredoc
		if takesHeredocs(cur) {
			for _, m := range heredocMarkers(cur) {
				var body strings.Builder
				closed := false
				for i < len(raw) {
					l := strings.TrimRight(raw[i], "\r")
					i++
					if m.strip {
						l = strings.TrimLeft(l, "\t")
					}
					if l == m.name {
						closed = true
						break
					}
					body.WriteString(l)
					body.WriteString("\n")
				}
				if !closed {
					return nil, nil, nil, fmt.Errorf("line %d: heredoc <<%s is never closed", start, m.name)
				}
				docs = append(docs, Heredoc{Name: m.name, Body: body.String(), Expand: !m.quoted})
			}
		}
		lines = append(lines, cur)
		starts = append(starts, start)
		heredocs = append(heredocs, docs)
	}
	return lines, starts, heredocs, nil
}

func takesHeredocs(line string) bool {
	op, _, _ := strings.Cut(strings.TrimSpace(line), " ")
	switch Op(strings.ToUpper(op)) {
	case OpRun, OpCopy, OpAdd:
		return true
	}
	return false
}

type heredocMarker struct {
	name   string
	strip  bool
	quoted bool
}

var heredocRe = regexp.MustCompile(`<<(-?)(["']?)([A-Za-z_][A-Za-z0-9_]*)(["']?)`)

func heredocMarkers(line string) []heredocMarker {
	var out []heredocMarker
	for _, m := range heredocRe.FindAllStringSubmatchIndex(line, -1) {
		if m[0] > 0 && line[m[0]-1] == '<' {
			continue
		}
		open, close := line[m[4]:m[5]], line[m[8]:m[9]]
		if open != close {
			continue
		}
		out = append(out, heredocMarker{name: line[m[6]:m[7]], strip: m[3] > m[2], quoted: open != ""})
	}
	return out
}

// HeredocSource reports whether a COPY or ADD source names one of its heredocs.
func HeredocSource(src string) (string, bool) {
	if m := heredocMarkers(src); len(m) == 1 && strings.HasPrefix(src, "<<") {
		return m[0].name, true
	}
	return "", false
}
