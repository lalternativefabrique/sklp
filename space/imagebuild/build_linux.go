//go:build linux

// Package imagebuild (runtime) executes a parsed multi-stage Dockerfile into a
// final rootfs, daemonless. It is the runtime half of the application-image
// builder; the pure parser lives in runner/imagebuild.
//
// Each stage is an overlay over its base, the rootfs PrepareImage extracted or
// a prior stage for `FROM <stage>`, mounted in a holder's namespaces; where no
// overlay can be mounted the base is copied into a directory instead. COPY/RUN
// instructions then mutate it. COPY --from=<stage> is a directory copy between two
// rootfs we own — the cheap multi-stage trick. The final stage's rootfs is the
// build output (Phase 1); OCI layer/push is layered on top later (Phase 2).
package imagebuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
	"github.com/lalternativefabrique/sklp/space"
	"github.com/lalternativefabrique/sklp/space/platform"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

// Options drive a build. ContextDir is the host build context (where COPY <src>
// reads from). Secrets maps a secret id to a host file path (RUN --mount=
// type=secret,id=X bind-mounts Secrets["X"] at the target during that RUN).
// CacheDir, when set, is a persistent host dir whose subdirs are bind-mounted at
// the standard toolchain cache paths during RUNs (go mod/build, pnpm/npm store),
// so go build / pnpm install reuse downloads + incremental output across builds
// without the cache landing in any layer — the transparent equivalent of
// BuildKit --mount=type=cache, needing no Dockerfile change.
type Options struct {
	ContextDir string
	Secrets    map[string]string // id -> host file path
	BuildArgs  map[string]string // --build-arg overrides for ARG values
	Platform   platform.Platform // target os/arch; zero = host
	CacheDir   string            // persistent host cache root ("" = no build cache)
	// NoStepCache runs every RUN, COPY and ADD even when an earlier build kept
	// its result.
	NoStepCache bool
	// RefreshStepCache runs them all too, and keeps the new results in place
	// of the earlier ones.
	RefreshStepCache bool
	fs               stageFS
	// Progress, when set, receives one human-readable line per build phase
	// (pull base, copy rootfs, each RUN/COPY, export) so the long, otherwise
	// silent steps — the ~1 GB `cp -a` of a base rootfs, the context scan — show
	// activity instead of looking hung. nil = silent.
	Progress io.Writer

	ignorer *parse.Ignorer // loaded from ContextDir/.dockerignore at build start

	cacheRoot  string
	mountCache string
	steps      *stepCache
	stageKeys  []string
}

// progressf writes one progress line (no-op when Progress is nil).
func (o Options) progressf(format string, a ...any) {
	if o.Progress == nil {
		return
	}
	fmt.Fprintf(o.Progress, "    [native] "+format+"\n", a...)
}

// timed runs fn and reports how long it took on the progress stream, so a build
// log says WHERE the wall-clock went instead of only what ran. Phases shorter
// than timedFloor stay silent: a 3-line build should not drown in "0.0s" noise.
// The label is emitted after fn so the duration is known — callers that must
// announce work BEFORE it starts (a long RUN) still progressf() first.
func (o Options) timed(label string, fn func() error) error {
	if o.Progress == nil {
		return fn()
	}
	start := time.Now()
	err := fn()
	if d := time.Since(start); d >= timedFloor {
		o.progressf("  ↳ %s took %.1fs", label, d.Seconds())
	}
	return err
}

// timedFloor is the shortest phase worth reporting a duration for.
const timedFloor = 500 * time.Millisecond

// standardCacheMounts derives the toolchain cache bind-mounts from a persistent
// host cache root. The targets are the default locations go/pnpm/npm read when
// HOME=/root (the step runner's HOME) — so an unmodified `go build` / `pnpm
// install` finds a warm cache. Each source is a subdir of cacheDir, shared
// across all builds on this host.
func standardCacheMounts(cacheDir string) []runnerbuild.CacheMount {
	if cacheDir == "" {
		return nil
	}
	j := func(p string) string { return filepath.Join(cacheDir, p) }
	return []runnerbuild.CacheMount{
		{Source: j("go-mod"), Target: "/root/go/pkg/mod"},
		{Source: j("go-build"), Target: "/root/.cache/go-build"},
		{Source: j("npm"), Target: "/root/.npm"},
		{Source: j("bun"), Target: "/root/.bun/install/cache"},
	}
}

// Result is a completed build: the final stage's rootfs dir plus the OCI config
// metadata gathered from ENV/WORKDIR/USER/ENTRYPOINT/CMD/EXPOSE.
type Result struct {
	// Rootfs is reachable from the host as a path, but cp, tar and runc must
	// run through EnterPID when it is set: see stageHolder.
	Rootfs     string
	Platform   platform.Platform
	Env        []string // KEY=value, declaration order
	Workdir    string
	User       string
	Entrypoint []string
	Cmd        []string
	Exposed    []string // ports as declared
	Labels     map[string]string
	Health     *parse.Healthcheck
	Shell      []string
	Volumes    []string
	StopSignal string
	OnBuild    []string

	holder *stageHolder
	merged string
	layers []string
	kept   *stepStore
	key    string
	base   baseImage
}

// baseImage is the registry image a stage starts from, through any FROM
// <stage> chain: its ref, the cache it was extracted into and its rootfs
// there. Empty for a stage that starts from scratch.
type baseImage struct {
	ref, cacheRoot, rootfs string
}

// EnterPID is the process whose user and mount namespaces hold Rootfs, 0 when
// Rootfs is a plain directory.
func (r Result) EnterPID() int {
	if r.holder == nil {
		return 0
	}
	return r.holder.pid
}

// Close unmounts the stage overlays; Rootfs is unreadable afterwards.
func (r Result) Close() {
	r.holder.close()
	r.kept.release()
}

// CopyRootfsTo copies Rootfs into dst, a plain directory that outlives Close.
func (r Result) CopyRootfsTo(dst string) error {
	return stageFS{holder: r.holder}.copyTree(r.Rootfs, dst)
}

// Build runs every stage of df in order and returns the final stage rootfs +
// config. workDir is a scratch dir (under the cache) where per-stage rootfs are
// materialised; it is the caller's to clean up. steps executes RUN commands
// (UnshareStepRunner in production).
//
// The caller must Close the Result once it is done reading Rootfs.
func Build(ctx context.Context, cacheRoot, workDir string, df *parse.Dockerfile, opts Options, steps runnerbuild.StepRunner) (Result, error) {
	if opts.ContextDir != "" {
		abs, err := filepath.Abs(opts.ContextDir)
		if err != nil {
			return Result{}, err
		}
		opts.ContextDir = abs
	}
	if err := space.KeepBaseBlobs(cacheRoot); err != nil {
		return Result{}, err
	}
	holder, inHolder := openStageHolder(ctx, steps, opts)
	if holder != nil {
		opts.fs = stageFS{holder: holder}
		res, err := build(ctx, cacheRoot, workDir, df, opts, inHolder)
		if err == nil {
			res.holder = holder
			return res, nil
		}
		lost := holder.lost(time.Second)
		state := holder.state()
		holder.close()
		if !lost || ctx.Err() != nil {
			return Result{}, fmt.Errorf("%w (stage holder %d: %s)", err, holder.pid, state)
		}
		opts.progressf("overlay holder lost (%s), rebuilding with copied stages", holder.cmd.ProcessState)
		workDir = filepath.Join(workDir, "copied")
	}
	opts.fs = stageFS{}
	return build(ctx, cacheRoot, workDir, df, opts, steps)
}

func build(ctx context.Context, cacheRoot, workDir string, df *parse.Dockerfile, opts Options, steps runnerbuild.StepRunner) (Result, error) {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return Result{}, err
	}
	// Load .dockerignore from the context root so host-context COPYs skip .git,
	// node_modules, secrets, etc. Absent file => ignore nothing. It applies ONLY
	// to copies from the host context, never to COPY --from=<stage>.
	if opts.ContextDir != "" {
		if b, err := os.ReadFile(filepath.Join(opts.ContextDir, ".dockerignore")); err == nil {
			opts.ignorer = parse.ParseDockerignore(string(b))
		}
	}
	// stageRootfs[i] is the on-disk rootfs of stage i once built. Needed so a
	// later COPY --from=<i or name> can read from it.
	stageRootfs := make([]string, len(df.Stages))
	stageLowers := make([][]string, len(df.Stages))

	// stageRes[i] is stage i's final Result (config after its instructions ran),
	// so a FROM <stage> inherits the referenced stage's full config the way Docker
	// does, not just its base image's.
	stageRes := make([]Result, len(df.Stages))

	// stageCfg[i] is stage i's inherited base config (env + default workdir/user/
	// entrypoint/cmd). A FROM <stage> inherits the referenced stage's config; a
	// FROM image inherits the pulled image's. The env is threaded into each RUN so
	// `go`/`node` resolve, and the rest seeds the stage Result as Docker defaults.
	stageCfg := make([]space.BaseConfig, len(df.Stages))
	stageBase := make([]baseImage, len(df.Stages))

	if opts.Platform.IsZero() {
		opts.Platform = platform.Host()
	}
	opts.cacheRoot = cacheRoot
	opts.mountCache = filepath.Join(cacheRoot, "run-mounts")
	if opts.CacheDir != "" {
		opts.mountCache = filepath.Join(opts.CacheDir, "mounts")
	}
	opts.BuildArgs = withPlatformArgs(opts.BuildArgs, opts.Platform)

	// Global ARGs (pre-FROM) form the build-arg scope visible to FROM lines and,
	// after an in-stage redeclaration, to a stage. --build-arg overrides win.
	globalArgs := resolveGlobalArgs(df.GlobalArgs, opts.BuildArgs)

	var kept *stepStore
	if opts.CacheDir != "" && !opts.NoStepCache && opts.fs.holder != nil {
		var err error
		if kept, err = openStepStore(cacheRoot); err != nil {
			opts.progressf("step cache unavailable: %v", err)
		}
	}
	built := false
	defer func() {
		if !built {
			kept.release()
		}
	}()
	opts.stageKeys = make([]string, len(df.Stages))
	platformKey := opts.Platform.OS + "/" + opts.Platform.Arch

	for i := range df.Stages {
		if df.Stages[i].BaseStageRef == "" {
			df.Stages[i].BaseImage = parse.Expand(df.Stages[i].BaseImage, globalArgs)
		}
	}
	pullCtx, stopPulls := context.WithCancel(ctx)
	bases, pullsDone := pullBasesAhead(pullCtx, cacheRoot, df.Stages, opts.Platform.Arch)
	defer func() {
		stopPulls()
		<-pullsDone
	}()

	for i := range df.Stages {
		st := &df.Stages[i]
		raw := filepath.Join(workDir, fmt.Sprintf("stage-%d", i))
		stageLabel := st.BaseImage
		if st.Name != "" {
			stageLabel = st.Name + " (" + st.BaseImage + ")"
		}
		opts.progressf("stage %d/%d: %s", i+1, len(df.Stages), stageLabel)

		var src string
		var lowers []string
		var startKey string
		if st.BaseStageRef != "" {
			j, ok := stageIndexByRef(df, stageRootfs, st.BaseStageRef)
			if !ok {
				return Result{}, fmt.Errorf("stage %d: FROM %q references an unbuilt stage", i, st.BaseStageRef)
			}
			src, lowers = stageRootfs[j], stageLowers[j]
			stageCfg[i] = cfgForStageRef(df, stageRes, st.BaseStageRef)
			stageBase[i] = stageBase[j]
			startKey = opts.stageKeys[j]
		} else if strings.EqualFold(st.BaseImage, "scratch") {
			empty := filepath.Join(workDir, fmt.Sprintf("scratch-%d", i))
			if err := os.MkdirAll(empty, 0o755); err != nil {
				return Result{}, err
			}
			src, lowers = empty, []string{empty}
			stageCfg[i] = space.BaseConfig{}
			startKey = baseStepKey("scratch", platformKey)
		} else {
			opts.progressf("  pulling + extracting base %s", st.BaseImage)
			pull := bases[st.BaseImage]
			var waited time.Duration
			select {
			case <-pull.done:
			default:
				started := time.Now()
				<-pull.done
				waited = time.Since(started)
			}
			if pull.took >= timedFloor {
				opts.progressf("  ↳ pull+extract base took %.1fs (%.1fs of it waited here)", pull.took.Seconds(), waited.Seconds())
			}
			if pull.err != nil {
				return Result{}, fmt.Errorf("stage %d: pull base %q: %w", i, st.BaseImage, pull.err)
			}
			baseRootfs, cfg := pull.rootfs, pull.cfg
			src, lowers = baseRootfs, []string{baseRootfs}
			stageCfg[i] = cfg
			stageBase[i] = baseImage{ref: st.BaseImage, cacheRoot: cacheRoot, rootfs: baseRootfs}
			startKey = baseStepKey(filepath.Base(baseRootfs), platformKey)
		}
		rootfs, own, err := opts.materializeStage(ctx, raw, src, lowers)
		if err != nil {
			return Result{}, fmt.Errorf("stage %d: base rootfs: %w", i, err)
		}
		stageRootfs[i], stageLowers[i] = rootfs, own
		opts.steps = newStepCache(kept, opts, raw, own, startKey)

		// Seed the stage Result with the base config so a Dockerfile that omits
		// WORKDIR/USER/ENTRYPOINT/CMD inherits the base's, like `docker build`.
		// Instructions in runStage override these per Docker semantics.
		res := seedResult(rootfs, stageCfg[i])
		if st.BaseStageRef != "" {
			j, _ := stageIndexByRef(df, stageRootfs, st.BaseStageRef)
			res.Health, res.Shell = stageRes[j].Health, stageRes[j].Shell
		}
		res.Platform = opts.Platform
		if err := runStage(ctx, df, stageRootfs, i, rootfs, opts, steps, stageCfg[i].Env, globalArgs, &res); err != nil {
			return Result{}, err
		}
		stageRes[i] = res
		if opts.steps != nil {
			own = opts.steps.layers()
			stageLowers[i] = own
			opts.stageKeys[i] = opts.steps.finalKey()
		}
		// Only the final stage's config is the build output.
		if i == len(df.Stages)-1 {
			res.Rootfs = rootfs
			res.merged, res.layers = raw, own
			res.kept, built = kept, true
			res.key = opts.stageKeys[i]
			res.base = stageBase[i]
			return res, nil
		}
	}
	return Result{}, fmt.Errorf("empty Dockerfile")
}

// cfgForStageRef returns the inherited config of the stage a FROM <stage>
// references, taken from that stage's final Result, so a stage built on a prior
// stage inherits its PATH and default workdir/user/entrypoint/cmd (Docker copies
// the referenced stage's full config to the new stage's base).
func cfgForStageRef(df *parse.Dockerfile, stageRes []Result, ref string) space.BaseConfig {
	for i := range df.Stages {
		if df.Stages[i].Name == ref {
			r := stageRes[i]
			return space.BaseConfig{
				Env:        r.Env,
				WorkingDir: r.Workdir,
				User:       r.User,
				Entrypoint: r.Entrypoint,
				Cmd:        r.Cmd,
				Labels:     r.Labels,
				Volumes:    r.Volumes,
				Exposed:    r.Exposed,
				StopSignal: r.StopSignal,
			}
		}
	}
	return space.BaseConfig{}
}

// seedResult builds the initial stage Result from the inherited base config:
// the base Env (so the final image keeps the base's PATH and a RUN resolves
// go/node), and the default Workdir/User/Entrypoint/Cmd an omitted instruction
// inherits. A Dockerfile ENV upserts onto this base env (Docker semantics).
func seedResult(rootfs string, base space.BaseConfig) Result {
	env := make([]string, len(base.Env))
	copy(env, base.Env)
	labels := map[string]string{}
	for k, v := range base.Labels {
		labels[k] = v
	}
	return Result{
		Rootfs:     rootfs,
		Labels:     labels,
		Env:        env,
		Workdir:    base.WorkingDir,
		User:       base.User,
		Entrypoint: base.Entrypoint,
		Cmd:        base.Cmd,
		Volumes:    slices.Clone(base.Volumes),
		Exposed:    slices.Clone(base.Exposed),
		StopSignal: base.StopSignal,
	}
}

// withPlatformArgs adds Docker's predefined platform ARGs (TARGETPLATFORM,
// TARGETOS, TARGETARCH, BUILDPLATFORM, BUILDOS, BUILDARCH) unless the caller
// set them, so a Dockerfile can cross-compile with GOARCH=$TARGETARCH.
func withPlatformArgs(args map[string]string, target platform.Platform) map[string]string {
	build := platform.Host()
	out := make(map[string]string, len(args)+6)
	for k, v := range args {
		out[k] = v
	}
	for k, v := range map[string]string{
		"TARGETPLATFORM": target.String(),
		"TARGETOS":       target.OS,
		"TARGETARCH":     target.Arch,
		"BUILDPLATFORM":  build.String(),
		"BUILDOS":        build.OS,
		"BUILDARCH":      build.Arch,
	} {
		if _, ok := out[k]; !ok {
			out[k] = v
		}
	}
	return out
}

// resolveGlobalArgs evaluates the pre-FROM ARG declarations into a Vars table:
// each ARG's default (with ${...} expanded against args resolved so far), then
// overridden by any matching --build-arg.
func resolveGlobalArgs(decls []parse.Instruction, buildArgs map[string]string) parse.Vars {
	v := parse.Vars{}
	for _, in := range decls {
		name, def, hasDefault := parse.ParseArg(in.Args)
		if hasDefault {
			v[name] = parse.Expand(def, v)
		}
		if ov, ok := buildArgs[name]; ok {
			v[name] = ov
		}
	}
	return v
}

// declaredNames collects every variable name stage idx could legitimately refer
// to: the pre-FROM global ARGs, every ARG the stage itself declares (wherever it
// sits, so a forward reference is still recognised as a Dockerfile name), and
// the base image's env keys. Anything outside this set is a shell variable as
// far as the builder is concerned and must survive expansion untouched.
func declaredNames(df *parse.Dockerfile, idx int, globalArgs parse.Vars, baseEnv []string) map[string]bool {
	out := make(map[string]bool, len(globalArgs)+len(baseEnv))
	for name := range globalArgs {
		out[name] = true
	}
	for _, in := range df.GlobalArgs {
		if name, _, _ := parse.ParseArg(in.Args); name != "" {
			out[name] = true
		}
	}
	for _, in := range df.Stages[idx].Instructions {
		if in.Op != parse.OpArg {
			continue
		}
		if name, _, _ := parse.ParseArg(in.Args); name != "" {
			out[name] = true
		}
	}
	for _, e := range baseEnv {
		if k, _, ok := strings.Cut(e, "="); ok {
			out[k] = true
		}
	}
	return out
}

// runStage executes one stage's instructions against its rootfs, accumulating
// config metadata into res. globalArgs is the pre-FROM build-arg scope; an
// in-stage `ARG NAME` pulls NAME into this stage's variable table (Docker
// semantics: global args are not visible until redeclared).
func runStage(ctx context.Context, df *parse.Dockerfile, stageRootfs []string, idx int, rootfs string, opts Options, steps runnerbuild.StepRunner, baseEnv []string, globalArgs parse.Vars, res *Result) error {
	st := &df.Stages[idx]
	// vars is this stage's build-time variable table (in-scope ARG + ENV values)
	// used to expand ${VAR}/$VAR in instruction arguments.
	vars := parse.Vars{}
	envNames := map[string]bool{}
	for _, e := range baseEnv {
		if k, v, ok := strings.Cut(e, "="); ok {
			vars[k] = v
			envNames[k] = true
		}
	}
	// declared holds every name the Dockerfile knows about, whether or not it is
	// in scope here. A name in vars expands to its value; a declared name absent
	// from vars expands to "" (an unredeclared global ARG, Docker semantics); a
	// name in neither is left verbatim for the shell, since a RUN body may define
	// and use its own shell variables the builder must not touch.
	declared := declaredNames(df, idx, globalArgs, baseEnv)
	var pendingRuns []runnerbuild.Step
	var pendingKey string
	// curWorkdir tracks the in-stage WORKDIR: every RUN runs from it (Docker
	// semantics) and a relative COPY dest is resolved against it. Seeded from the
	// base image's WorkingDir (res.Workdir); "/" when the base sets none.
	curWorkdir := res.Workdir
	if curWorkdir == "" {
		curWorkdir = "/"
	}
	keyState := func() stepState {
		return stepState{User: res.User, Workdir: curWorkdir, Env: mergeEnv(baseEnv, res.Env), BuildArgs: vars}
	}

	// stageRunner re-stages the runner with the base image env plus the
	// Dockerfile ENV accumulated so far (res.Env), so RUN sees ENV declared
	// earlier in the stage — e.g. www's VITE_* set from ARG before
	// `pnpm run build`. WithStage exports imageEnv before every RUN, identically
	// across all runner impls. Re-staged per flush since res.Env grows as ENV
	// instructions are processed.
	if r, ok := steps.(interface{ WithRootfsTmp() runnerbuild.StepRunner }); ok {
		steps = r.WithRootfsTmp()
	}
	stageRunner := func(extra ...runnerbuild.CacheMount) runnerbuild.StepRunner {
		return steps.WithStage(mergeEnv(baseEnv, res.Env), withMounts(standardCacheMounts(opts.CacheDir), extra))
	}

	flushRuns := func() error {
		if len(pendingRuns) == 0 {
			return nil
		}
		// Batched RUNs execute here, not where their progress line was printed,
		// so this is the only place their real cost can be attributed.
		label := fmt.Sprintf("%d RUN(s)", len(pendingRuns))
		runs := pendingRuns
		pendingRuns = nil
		return opts.steps.unit(ctx, pendingKey, label, func() error {
			return opts.timed(label, func() error { return runnerbuild.ExecSteps(ctx, stageRunner(), rootfs, runs) })
		})
	}

	for _, in := range st.Instructions {
		// ARG controls the variable table and must be handled BEFORE expansion of
		// other instructions; it never itself expands a command. Everything else
		// gets ${VAR}/$VAR expanded against the current stage vars (Docker
		// build-time expansion) — except ENTRYPOINT/CMD, which Docker does not
		// expand at build time.
		if in.Op == parse.OpArg {
			opts.steps.advance(keyState(), in, "")
			name, def, hasDefault := parse.ParseArg(in.Args)
			switch {
			case envNames[name]:
			case opts.BuildArgs[name] != "":
				vars[name] = opts.BuildArgs[name]
			case hasDefault:
				vars[name] = parse.Expand(def, vars)
			default:
				// Bare in-stage `ARG NAME`: pull the value from the global scope
				// if declared there (Docker semantics), else it stays unset.
				if gv, ok := globalArgs[name]; ok {
					vars[name] = gv
				}
			}
			continue
		}
		if in.Op != parse.OpEntrypoint && in.Op != parse.OpCmd {
			expand := parse.ExpandKnown
			if in.Op == parse.OpRun {
				expand = parse.ExpandForShell
			}
			in.Args = expand(in.Args, vars, declared)
			in.Heredocs = expandHeredocs(in.Heredocs, vars, declared, expand)
		}
		sources := ""
		if opts.steps != nil && (in.Op == parse.OpCopy || in.Op == parse.OpAdd) {
			var err error
			if sources, err = opts.steps.copySources(ctx, df, stageRootfs, in); err != nil {
				opts.steps.disable(err.Error())
			}
		}
		if opts.steps != nil && in.Op == parse.OpRun {
			if r, err := parse.ParseRun(in.Args); err == nil && len(r.Binds) > 0 {
				if sources, err = opts.steps.bindSources(ctx, df, stageRootfs, r.Binds); err != nil {
					opts.steps.disable(err.Error())
				}
			}
		}
		unitKey := opts.steps.advance(keyState(), in, sources)
		switch in.Op {
		case parse.OpRun:
			r, err := parse.ParseRun(in.Args)
			if err != nil {
				return fmt.Errorf("stage %d line %d: %w", idx, in.Line, err)
			}
			step := runnerbuild.Step{Argv: runArgv(r.Cmd, in.Heredocs, res.Shell), User: res.User, Dir: curWorkdir}
			if len(r.Secrets) > 0 || len(r.Caches) > 0 || len(r.Binds) > 0 {
				if err := flushRuns(); err != nil {
					return fmt.Errorf("stage %d: run: %w", idx, err)
				}
				mounts, err := runCacheMounts(opts.mountCache, r.Caches)
				if err != nil {
					return fmt.Errorf("stage %d line %d: %w", idx, in.Line, err)
				}
				binds, err := opts.bindMounts(ctx, df, stageRootfs, rootfs, curWorkdir, r.Binds)
				if err != nil {
					return fmt.Errorf("stage %d line %d: %w", idx, in.Line, err)
				}
				mounts = append(mounts, binds.mounts...)
				opts.progressf("  RUN (mounts) %s", abbrev(r.Cmd))
				err = opts.steps.unit(ctx, unitKey, "RUN (mounts) "+abbrev(r.Cmd), func() error {
					return opts.timed("RUN (mounts)", func() error {
						if len(r.Secrets) == 0 {
							return runnerbuild.ExecSteps(ctx, stageRunner(mounts...), rootfs, []runnerbuild.Step{step})
						}
						return runWithSecrets(ctx, rootfs, r, step, opts, stageRunner(mounts...))
					})
				})
				binds.release()
				if err != nil {
					return fmt.Errorf("stage %d line %d: run: %w", idx, in.Line, err)
				}
				continue
			}
			opts.progressf("  RUN %s", abbrev(r.Cmd))
			pendingRuns = append(pendingRuns, step)
			pendingKey = unitKey

		case parse.OpCopy, parse.OpAdd:
			if err := flushRuns(); err != nil {
				return fmt.Errorf("stage %d: run before copy: %w", idx, err)
			}
			opts.progressf("  %s %s", in.Op, abbrev(in.Args))
			if err := opts.steps.unit(ctx, unitKey, string(in.Op)+" "+abbrev(in.Args), func() error {
				return opts.timed(string(in.Op), func() error {
					return doCopy(ctx, df, stageRootfs, idx, rootfs, in, opts, curWorkdir)
				})
			}); err != nil {
				return fmt.Errorf("stage %d line %d: %s: %w", idx, in.Line, strings.ToLower(string(in.Op)), err)
			}
		case parse.OpShell:
			sh, err := parse.ParseShell(in.Args)
			if err != nil {
				return fmt.Errorf("stage %d line %d: %w", idx, in.Line, err)
			}
			res.Shell = sh

		case parse.OpEnv:
			if err := flushRuns(); err != nil {
				return fmt.Errorf("stage %d: run before env: %w", idx, err)
			}
			// One ENV may declare several KEY=value pairs (and they may be
			// backslash-continued across lines, joined by the parser). Handle them
			// all, not just the first '=' — else `ENV A=a B=b` mis-parses as
			// A="a B=b". This is what carries www's VITE_* into the build.
			for _, e := range parse.ParseEnv(in.Args) {
				// ENV joins the variable table so later instructions can ${VAR} it.
				vars[e.Key] = e.Value
				envNames[e.Key] = true
				declared[e.Key] = true
				res.Env = upsertEnv(res.Env, e.Key, e.Value)
			}
		case parse.OpWorkdir:
			if err := flushRuns(); err != nil {
				return fmt.Errorf("stage %d: run before workdir: %w", idx, err)
			}
			w := strings.TrimSpace(in.Args)
			// WORKDIR may be relative to the previous one (Docker semantics).
			if !strings.HasPrefix(w, "/") {
				w = filepath.Join(curWorkdir, w)
			}
			curWorkdir = w
			res.Workdir = w
			// Create it so a subsequent COPY/RUN into it works even before any
			// command mkdir's it (Docker auto-creates WORKDIR).
			if err := opts.fs.mkdirAll(filepath.Join(rootfs, w)); err != nil {
				return fmt.Errorf("stage %d: workdir %s: %w", idx, w, err)
			}
		case parse.OpUser:
			res.User = strings.TrimSpace(in.Args)
		case parse.OpEntrypoint:
			res.Entrypoint = parse.ParseExecShell(in.Args, res.Shell)
			// Docker semantics: declaring ENTRYPOINT resets any inherited CMD to
			// nil (the base's default arguments no longer apply to a new entrypoint).
			// A CMD later in this stage re-sets it.
			res.Cmd = nil
		case parse.OpCmd:
			res.Cmd = parse.ParseExecShell(in.Args, res.Shell)
		case parse.OpExpose:
			res.Exposed = append(res.Exposed, strings.Fields(in.Args)...)
		case parse.OpLabel:
			for _, l := range parse.ParseEnv(in.Args) {
				res.Labels[l.Key] = l.Value
			}
		case parse.OpHealth:
			h, err := parse.ParseHealthcheck(in.Args)
			if err != nil {
				return fmt.Errorf("stage %d line %d: %w", idx, in.Line, err)
			}
			res.Health = h
		case parse.OpVolume:
			for _, v := range parse.ParseVolume(in.Args) {
				if !slices.Contains(res.Volumes, v) {
					res.Volumes = append(res.Volumes, v)
				}
			}
		case parse.OpStopSignal:
			res.StopSignal = strings.TrimSpace(in.Args)
		case parse.OpOnbuild:
			res.OnBuild = append(res.OnBuild, strings.TrimSpace(in.Args))
		}
	}
	return flushRuns()
}

// doCopy executes a COPY instruction: from a prior stage rootfs (--from) or the
// host build context, into the current rootfs.
func doCopy(ctx context.Context, df *parse.Dockerfile, stageRootfs []string, idx int, rootfs string, in parse.Instruction, opts Options, curWorkdir string) error {
	c, err := parse.ParseCopy(in.Args)
	if err != nil {
		return err
	}
	add := in.Op == parse.OpAdd
	switch {
	case add && c.From != "":
		return fmt.Errorf("ADD --from is not supported, use COPY --from")
	case !add && c.Checksum != "":
		return fmt.Errorf("--checksum is only valid on ADD")
	}
	scratch, err := os.MkdirTemp(opts.cacheRoot, "sklp-copy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	var srcRoot string
	var ig *parse.Ignorer // applied ONLY to host-context copies, never COPY --from
	if c.From != "" {
		src, ok := stageRootfsByRef(df, stageRootfs, c.From)
		switch {
		case ok:
		case namesStage(df, c.From):
			return fmt.Errorf("COPY --from=%q: stage not built", c.From)
		default:
			opts.progressf("  pulling %s for COPY --from", c.From)
			var err error
			src, _, err = space.PrepareImageWithConfigFor(ctx, opts.cacheRoot, c.From, opts.Platform.Arch)
			if err != nil {
				return fmt.Errorf("COPY --from=%q: pull image: %w", c.From, err)
			}
		}
		srcRoot = src
	} else {
		srcRoot = opts.ContextDir
		ig = opts.ignorer
	}
	// A relative COPY dest (e.g. `./lib/transcribe/`) is relative to the current
	// WORKDIR (Docker semantics); an absolute dest is used as-is. filepath.Join
	// drops a trailing slash, so carry the "is a directory dest" marker (the
	// original trailing "/") separately for copyInto's file-vs-dir decision.
	dst := c.Dst
	if !strings.HasPrefix(dst, "/") {
		dst = filepath.Join(curWorkdir, dst)
	}
	dstDecl := dst
	if strings.HasSuffix(c.Dst, "/") {
		dstDecl += "/"
	}
	dstAbs := filepath.Join(rootfs, dst)
	_, statErr := os.Lstat(dstAbs)
	dstCreated := os.IsNotExist(statErr)
	var copied []string
	for _, s := range c.Srcs {
		// Docker expands wildcards in COPY sources (e.g. `pnpm-lock.yaml*`,
		// `*.json`). Glob each source against its root; a source with no meta
		// character globs to itself, so the literal path is preserved. A pattern
		// that matches nothing is an error (Docker fails the build the same way),
		// surfaced via the stat in copyInto on the un-expanded path.
		var matches []string
		root, sig, extract := srcRoot, ig, add
		switch name, heredoc := parse.HeredocSource(s); {
		case heredoc:
			p, err := writeHeredoc(scratch, name, in.Heredocs)
			if err != nil {
				return err
			}
			matches, root, sig, extract = []string{p}, scratch, nil, false
		case add && isRemote(s):
			p, err := download(ctx, s, c.Checksum, scratch)
			if err != nil {
				return err
			}
			matches, root, sig, extract = []string{p}, scratch, nil, false
		default:
			if c.Checksum != "" {
				return fmt.Errorf("ADD --checksum needs a URL source, got %q", s)
			}
			var gerr error
			matches, gerr = filepath.Glob(filepath.Join(srcRoot, s))
			if gerr != nil || len(matches) == 0 {
				// No match (or a malformed pattern): fall back to the literal path so
				// the error message names the source the user wrote.
				matches = []string{filepath.Join(srcRoot, s)}
			}
		}
		for _, srcAbs := range matches {
			if extract && isTarArchive(srcAbs) && !ignoredFile(root, srcAbs, sig) {
				names, err := extractArchive(opts.fs, srcAbs, dstAbs)
				if err != nil {
					return fmt.Errorf("%s -> %s: %w", s, c.Dst, err)
				}
				copied = append(copied, names...)
				continue
			}
			if err := copyInto(opts.fs, srcAbs, dstAbs, dstDecl, root, sig, scratch); err != nil {
				return fmt.Errorf("%s -> %s: %w", s, c.Dst, err)
			}
			copied = append(copied, copiedPaths(srcAbs, dstAbs, dstDecl)...)
		}
	}
	if dstCreated && (c.Chown != "" || c.Chmod != "") {
		if fi, err := os.Stat(dstAbs); err == nil && fi.IsDir() {
			copied = append(copied, dstAbs)
		}
	}
	return applyCopyOwnership(opts.fs, rootfs, c, copied)
}

// copiedPaths names what copyInto wrote for srcAbs: the entries of a copied
// directory, or the single file target.
func copiedPaths(srcAbs, dstAbs, dstDecl string) []string {
	fi, err := os.Stat(srcAbs)
	if err != nil {
		return nil
	}
	if !fi.IsDir() {
		if strings.HasSuffix(dstDecl, "/") {
			return []string{filepath.Join(dstAbs, filepath.Base(srcAbs))}
		}
		return []string{dstAbs}
	}
	entries, err := os.ReadDir(srcAbs)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		p := filepath.Join(dstAbs, e.Name())
		if _, err := os.Lstat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func applyCopyOwnership(fs stageFS, rootfs string, c parse.CopySpec, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	if c.Chown != "" {
		uid, gid, err := resolveOwner(rootfs, c.Chown)
		if err != nil {
			return err
		}
		if err := fs.run(append([]string{"chown", "-hR", fmt.Sprintf("%d:%d", uid, gid)}, paths...)...); err != nil {
			return fmt.Errorf("COPY --chown=%s: %w", c.Chown, err)
		}
	}
	if c.Chmod != "" {
		if err := fs.run(append([]string{"chmod", "-R", c.Chmod}, paths...)...); err != nil {
			return fmt.Errorf("COPY --chmod=%s: %w", c.Chmod, err)
		}
	}
	return nil
}

// resolveOwner turns a --chown value into numeric ids, looking names up in the
// stage's own /etc/passwd and /etc/group as Docker does. A user without a group
// takes the user's uid as gid, which is Docker's rule too.
func resolveOwner(rootfs, spec string) (int, int, error) {
	user, group, hasGroup := strings.Cut(spec, ":")
	uid, err := lookupID(filepath.Join(rootfs, "etc", "passwd"), user)
	if err != nil {
		return 0, 0, fmt.Errorf("COPY --chown=%s: user %w", spec, err)
	}
	if !hasGroup {
		return uid, uid, nil
	}
	gid, err := lookupID(filepath.Join(rootfs, "etc", "group"), group)
	if err != nil {
		return 0, 0, fmt.Errorf("COPY --chown=%s: group %w", spec, err)
	}
	return uid, gid, nil
}

func lookupID(dbFile, name string) (int, error) {
	if id, err := strconv.Atoi(name); err == nil {
		return id, nil
	}
	b, err := os.ReadFile(dbFile)
	if err != nil {
		return 0, fmt.Errorf("%q: %w", name, err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, ":")
		if len(f) >= 3 && f[0] == name {
			return strconv.Atoi(f[2])
		}
	}
	return 0, fmt.Errorf("%q not found in %s", name, filepath.Base(dbFile))
}

// shellQuoteArg single-quotes a path for use in the in-rootfs shell (the WORKDIR
// in a `cd` prefix), escaping embedded single quotes.
func shellQuoteArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// abbrev collapses a multi-line / long instruction body to one short line for a
// progress message (the full text is in the captured RUN output anyway).
func abbrev(s string) string {
	s = strings.Join(strings.Fields(s), " ") // collapse newlines/continuations
	const max = 70
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}

// stageRootfsByRef resolves a --from / FROM stage reference (name or index) to
// its built rootfs path.
func stageRootfsByRef(df *parse.Dockerfile, stageRootfs []string, ref string) (string, bool) {
	i, ok := stageIndexByRef(df, stageRootfs, ref)
	if !ok {
		return "", false
	}
	return stageRootfs[i], true
}

func stageIndexByRef(df *parse.Dockerfile, stageRootfs []string, ref string) (int, bool) {
	for i := range df.Stages {
		if df.Stages[i].Name == ref && stageRootfs[i] != "" {
			return i, true
		}
	}
	var idx int
	if _, err := fmt.Sscanf(ref, "%d", &idx); err == nil && idx >= 0 && idx < len(stageRootfs) && stageRootfs[idx] != "" {
		return idx, true
	}
	return 0, false
}

func upsertEnv(env []string, k, v string) []string {
	for i, kv := range env {
		if strings.HasPrefix(kv, k+"=") {
			env[i] = k + "=" + v
			return env
		}
	}
	return append(env, k+"="+v)
}

// mergeEnv overlays Dockerfile ENV (over) onto the base image env (base): a key
// in over replaces the same key in base (Docker semantics — ENV shadows the base
// image's value), new keys are appended in declaration order. Neither input is
// mutated; over is already deduped (built via upsertEnv).
func mergeEnv(base, over []string) []string {
	out := make([]string, len(base))
	copy(out, base)
	for _, kv := range over {
		k, v, _ := strings.Cut(kv, "=")
		out = upsertEnv(out, k, v)
	}
	return out
}

// cpA runs `cp -a <args>` from inside the SAME mapped-root user namespace the RUN
// steps (and tarRootfsInUserns) use, so it can read/create/chown files owned by
// the build's mapped subuid range. A stage rootfs frequently holds such files:
// `RUN chown app:app .next` (Docker's Next.js standalone pattern) makes .next
// owned by container uid 1001 → host subuid 101000, which the caller's real uid
// cannot write into. Outside the userns `cp` fails with "Permission denied" /
// "Operation not permitted" (preserving times on a subuid-owned dir).
//
// When this process is itself already nested in a user namespace (a Space CI
// runner), it is already root against that mapping — cp runs directly, with no
// `unshare --user`: a nested child uid_map may only name uids the parent maps,
// and writing even --map-root-user's identity map is refused there.
//
// Real root of the initial namespace (the macOS vz guest, a privileged CI pod)
// also runs cp directly: --map-root-user alone maps only id 0, so cp's chown to
// any other owner of the source (gid shadow, utmp, mail…) fails with EINVAL.
func cpA(args ...string) error {
	argv := cpArgv(runnerbuild.NestedUserns(), os.Getuid(), args)
	out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, string(out))
	}
	return nil
}

func cpArgv(nested bool, uid int, args []string) []string {
	return usernsArgv(nested, uid, append([]string{"cp", "-a"}, args...))
}

func usernsArgv(nested bool, uid int, argv []string) []string {
	if nested || uid == 0 {
		return argv
	}
	return append([]string{"unshare", "--user", "--map-root-user",
		"--map-users=1:100000:65535", "--map-groups=1:100000:65535",
		"--fork"}, argv...)
}

// copyInto copies a host/stage path into the destination, creating parent dirs.
// If dst ends in "/" (or src is a dir), src is copied as a child; otherwise src
// is copied to the exact dst path (Docker COPY file semantics). When ig is non-
// nil (a host-context copy), paths matching .dockerignore are skipped; ctxRoot
// is the context root so ignore patterns are matched against context-relative
// paths.
func copyInto(fs stageFS, srcAbs, dstAbs, dstDecl, ctxRoot string, ig *parse.Ignorer, scratch string) error {
	fi, err := os.Stat(srcAbs)
	if err != nil {
		return err
	}
	// A single ignored file: nothing to copy.
	if ig != nil && !fi.IsDir() {
		if rel, ok := contextRel(ctxRoot, srcAbs); ok && ig.Ignored(rel) {
			return nil
		}
	}
	// Docker COPY semantics:
	//   - a DIRECTORY source: its CONTENTS are copied into dst (the dir itself is
	//     never nested), dst created as needed.
	//   - a FILE source with dst ending in "/": the file lands at dst/<basename>.
	//   - a FILE source with an exact dst: copied to that exact path.
	if fi.IsDir() {
		_, err := os.Lstat(dstAbs)
		dstExisted := !os.IsNotExist(err)
		if err := fs.mkdirAll(dstAbs); err != nil {
			return err
		}
		if ig != nil {
			return copyTreeFiltered(fs, srcAbs, dstAbs, dstExisted, ctxRoot, ig, scratch)
		}
		return copyDirContents(fs, srcAbs, dstAbs, dstExisted)
	}
	// File source.
	target := dstAbs
	if strings.HasSuffix(dstDecl, "/") {
		if err := fs.mkdirAll(dstAbs); err != nil {
			return err
		}
		target = filepath.Join(dstAbs, filepath.Base(srcAbs))
	} else if err := fs.mkdirAll(filepath.Dir(dstAbs)); err != nil {
		return err
	}
	return fs.cpA(srcAbs, target)
}

// copyTreeFiltered copies src (a context dir) to dst, skipping any path the
// .dockerignore matches (relative to ctxRoot); an ignored directory is pruned.
// The kept tree is staged in scratch first, so the copy into the stage goes
// through fs like any other and reaches directories an image user owns.
func copyTreeFiltered(fs stageFS, src, dst string, dstExisted bool, ctxRoot string, ig *parse.Ignorer, scratch string) error {
	stage, err := os.MkdirTemp(scratch, "ctx-")
	if err != nil {
		return err
	}
	dirModes := map[string]os.FileMode{}
	defer func() {
		for dir := range dirModes {
			_ = os.Chmod(dir, 0o700)
		}
		_ = os.RemoveAll(stage)
	}()
	err = filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, ok := contextRel(ctxRoot, p)
		if ok && ig.Ignored(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		inner, _ := filepath.Rel(src, p)
		target := filepath.Join(stage, inner)
		if d.IsDir() {
			info, e := d.Info()
			if e != nil {
				return e
			}
			dirModes[target] = info.Mode() & (os.ModePerm | os.ModeSetgid | os.ModeSticky)
			return os.MkdirAll(target, 0o700)
		}
		out, e := exec.Command("cp", "-a", p, target).CombinedOutput()
		if e != nil {
			return fmt.Errorf("%w: %s", e, string(out))
		}
		return nil
	})
	if err != nil {
		return err
	}
	for dir, mode := range dirModes {
		if err := os.Chmod(dir, mode); err != nil {
			return err
		}
	}
	return copyDirContents(fs, stage, dst, dstExisted)
}

// copyDirContents copies the entries of src into dst. `cp -a src/. dst` would
// also stamp src's own owner and mode on dst, so a dst that already existed
// gets only the entries and keeps its metadata, as Docker's COPY does.
func copyDirContents(fs stageFS, src, dst string, dstExisted bool) error {
	if !dstExisted {
		return fs.cpA(src+"/.", dst)
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	args := make([]string, 0, len(entries)+1)
	for _, e := range entries {
		args = append(args, filepath.Join(src, e.Name()))
	}
	return fs.cpA(append(args, dst)...)
}

// contextRel turns an absolute path under ctxRoot into a slash, context-relative
// path for ignore matching. ok=false if p is not under ctxRoot.
func contextRel(ctxRoot, p string) (string, bool) {
	rel, err := filepath.Rel(ctxRoot, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// namesStage reports whether ref is a stage of df, built or not: Docker reads
// any other --from value as an image reference.
func namesStage(df *parse.Dockerfile, ref string) bool {
	for i, st := range df.Stages {
		if st.Name == ref || strconv.Itoa(i) == ref {
			return true
		}
	}
	return false
}

func withMounts(base, extra []runnerbuild.CacheMount) []runnerbuild.CacheMount {
	if len(extra) == 0 {
		return base
	}
	out := append([]runnerbuild.CacheMount{}, extra...)
	for _, m := range base {
		if !slices.ContainsFunc(extra, func(e runnerbuild.CacheMount) bool { return e.Target == m.Target }) {
			out = append(out, m)
		}
	}
	return out
}

// runCacheMounts maps RUN --mount=type=cache requests to persistent host dirs,
// one per cache id, shared by every build on this machine as BuildKit's are.
func runCacheMounts(root string, caches []parse.CacheMount) ([]runnerbuild.CacheMount, error) {
	var out []runnerbuild.CacheMount
	for _, c := range caches {
		if !strings.HasPrefix(c.Target, "/") {
			return nil, fmt.Errorf("RUN --mount=type=cache: target %q must be absolute", c.Target)
		}
		sum := sha256.Sum256([]byte(c.ID))
		src := filepath.Join(root, hex.EncodeToString(sum[:8]))
		if err := os.MkdirAll(src, 0o755); err != nil {
			return nil, err
		}
		out = append(out, runnerbuild.CacheMount{
			Source: src,
			Target: filepath.Clean(c.Target),
			Owner:  &runnerbuild.MountOwner{UID: c.UID, GID: c.GID, Mode: c.Mode},
		})
	}
	return out, nil
}

type basePull struct {
	done   chan struct{}
	rootfs string
	cfg    space.BaseConfig
	took   time.Duration
	err    error
}

// pullBasesAhead pulls the base image of every stage, in stage order and one
// at a time, while the stages run: the base of a later stage is ready when the
// stage before it is done. One at a time, because the pulls share the layer
// download directory.
func pullBasesAhead(ctx context.Context, cacheRoot string, stages []parse.Stage, arch string) (map[string]*basePull, <-chan struct{}) {
	pulls := map[string]*basePull{}
	var order []string
	for _, st := range stages {
		if st.BaseStageRef != "" || strings.EqualFold(st.BaseImage, "scratch") {
			continue
		}
		if _, ok := pulls[st.BaseImage]; !ok {
			pulls[st.BaseImage] = &basePull{done: make(chan struct{})}
			order = append(order, st.BaseImage)
		}
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		var failed error
		for _, ref := range order {
			p := pulls[ref]
			if failed != nil {
				p.err = fmt.Errorf("not pulled, an earlier base failed: %w", failed)
				close(p.done)
				continue
			}
			started := time.Now()
			p.rootfs, p.cfg, p.err = space.PrepareImageWithConfigFor(ctx, cacheRoot, ref, arch)
			p.took = time.Since(started)
			failed = p.err
			close(p.done)
		}
	}()
	return pulls, finished
}
