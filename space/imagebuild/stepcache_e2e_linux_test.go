//go:build linux

package imagebuild

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
	"github.com/lalternativefabrique/sklp/space/embed"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

func buildWithStepCache(t *testing.T, cache, contextDir, dockerfile string, cached bool) (map[string]layerEntry, string) {
	t.Helper()
	return buildWithOptions(t, cache, dockerfile, Options{ContextDir: contextDir, NoStepCache: !cached})
}

func buildWithOptions(t *testing.T, cache, dockerfile string, opts Options) (map[string]layerEntry, string) {
	t.Helper()
	df, err := parse.Parse(dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	slirp, err := embed.ExtractSlirp(cache)
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(cache, "work", fmt.Sprintf("steps-%d", time.Now().UnixNano()))
	t.Cleanup(func() { removeBuildDir(t, work) })
	runner := runnerbuild.RuncStepRunner{CacheRoot: cache, SlirpBin: slirp, Stdout: os.Stderr, Stderr: os.Stderr}
	var progress strings.Builder
	opts.CacheDir, opts.Progress = filepath.Join(cache, "runcache"), &progress
	res, err := Build(context.Background(), cache, filepath.Join(work, "stages"), df, opts, runner)
	if err != nil {
		t.Fatalf("build: %v\n%s", err, progress.String())
	}
	defer res.Close()
	img, err := ExportImage(context.Background(), res, filepath.Join(work, "oci"))
	if err != nil {
		t.Fatalf("export: %v\n%s", err, progress.String())
	}
	return readLayer(t, img), progress.String()
}

func layerDifferences(want, got map[string]layerEntry) string {
	var diffs []string
	for p, e := range want {
		g, ok := got[p]
		switch {
		case !ok:
			diffs = append(diffs, "missing "+p)
		case e.Type != g.Type || e.Mode != g.Mode || e.UID != g.UID || e.GID != g.GID || e.Sum != g.Sum || e.Symlink != g.Symlink || e.Xattrs != g.Xattrs:
			diffs = append(diffs, fmt.Sprintf("differs %s: %+v vs %+v", p, e, g))
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			diffs = append(diffs, "extra "+p)
		}
	}
	sort.Strings(diffs)
	return strings.Join(diffs, "\n")
}

const stepCacheDockerfile = `FROM ` + alpineECR + ` AS build
WORKDIR /src
COPY input.txt ./
RUN tr a-z A-Z < input.txt > upper.txt && date +%s%N > stamp

FROM ` + alpineECR + `
RUN adduser -D -u 1001 app && mkdir /srv/data && chown app:app /srv/data
RUN rm /etc/motd && rm -rf /media && mkdir /media && echo kept > /media/new
WORKDIR /app
COPY --chown=app:app code.txt ./
COPY --from=build /src/upper.txt /src/stamp ./
USER app
RUN --mount=type=cache,target=/tmp/c cat code.txt upper.txt > /srv/data/out
`

func TestBuild_StepCacheReusesUnchangedStepsAndBuildsTheSameImage(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(ctxDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("input.txt", "hello\n")
	write("code.txt", "v1\n")

	first, progress := buildWithStepCache(t, cache, ctxDir, stepCacheDockerfile, true)
	if strings.Contains(progress, "CACHED") {
		t.Fatalf("a first build found cached steps:\n%s", progress)
	}
	stamp := first["/app/stamp"].Sum

	second, progress := buildWithStepCache(t, cache, ctxDir, stepCacheDockerfile, true)
	if n := strings.Count(progress, "CACHED"); n != 6 {
		t.Errorf("an unchanged rebuild reused %d units, want 6:\n%s", n, progress)
	}
	if d := layerDifferences(first, second); d != "" {
		t.Errorf("the cached rebuild differs from the build that filled the cache:\n%s", d)
	}

	write("code.txt", "v2\n")
	third, progress := buildWithStepCache(t, cache, ctxDir, stepCacheDockerfile, true)
	if n := strings.Count(progress, "CACHED"); n != 3 {
		t.Errorf("after a change to code.txt %d units were reused, want 3:\n%s", n, progress)
	}
	if third["/app/stamp"].Sum != stamp {
		t.Error("the build stage ran again although its inputs did not change")
	}
	if third["/app/code.txt"].Sum != sum("v2\n") || third["/srv/data/out"].Sum != sum("v2\nHELLO\n") {
		t.Errorf("stale content after the change: code %+v, out %+v", third["/app/code.txt"], third["/srv/data/out"])
	}

	uncached, _ := buildWithStepCache(t, cache, ctxDir, stepCacheDockerfile, false)
	delete(uncached, "/app/stamp")
	delete(third, "/app/stamp")
	if d := layerDifferences(uncached, third); d != "" {
		t.Errorf("the cached build differs from a build without the cache:\n%s", d)
	}
	if _, ok := third["/etc/motd"]; ok {
		t.Error("/etc/motd removed by a cached RUN is back")
	}
	if _, ok := third["/media/new"]; !ok {
		t.Error("/media/new written by a cached RUN is missing")
	}
}

func TestBuild_StepCacheStageBuiltOnACachedStage(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := t.TempDir()
	dockerfile := `FROM ` + alpineECR + ` AS a
RUN echo one > /one && rm /etc/motd
WORKDIR /w
RUN echo two > two

FROM a AS b
RUN cat /one two > /three && ln /one /one.link
`
	want, _ := buildWithStepCache(t, cache, ctxDir, dockerfile, false)
	buildWithStepCache(t, cache, ctxDir, dockerfile, true)
	got, progress := buildWithStepCache(t, cache, ctxDir, dockerfile, true)
	if n := strings.Count(progress, "CACHED"); n != 3 {
		t.Errorf("%d units reused, want 3:\n%s", n, progress)
	}
	if d := layerDifferences(want, got); d != "" {
		t.Errorf("a stage built on a cached stage differs:\n%s", d)
	}
	if got["/one"].Group == "" || got["/one"].Group != got["/one.link"].Group {
		t.Errorf("hardlink across cached layers split: %+v %+v", got["/one"], got["/one.link"])
	}
}

func TestBuild_StepCacheStopsWhenTheLayerStackIsFull(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := t.TempDir()
	var df strings.Builder
	df.WriteString("FROM " + alpineECR + "\n")
	const units = 60
	for i := 0; i < units; i++ {
		name := fmt.Sprintf("f%d", i)
		if err := os.WriteFile(filepath.Join(ctxDir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&df, "COPY %s /files/\n", name)
	}
	buildWithStepCache(t, cache, ctxDir, df.String(), true)
	got, progress := buildWithStepCache(t, cache, ctxDir, df.String(), true)
	hits := strings.Count(progress, "CACHED")
	if hits < 30 || hits >= units {
		t.Errorf("%d of %d units reused, want at least 30 and the stack limit reached:\n%s", hits, units, progress)
	}
	if !strings.Contains(progress, "step cache off") {
		t.Errorf("the build never said it stopped caching:\n%s", progress)
	}
	for i := 0; i < units; i++ {
		name := fmt.Sprintf("f%d", i)
		if got["/files/"+name].Sum != sum(name) {
			t.Errorf("/files/%s: %+v", name, got["/files/"+name])
		}
	}
}

func TestBuild_StepCacheFollowsWhatABindMountShows(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := t.TempDir()
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(ctxDir, "lock.txt"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dockerfile := `FROM ` + alpineECR + ` AS deps
RUN --mount=type=bind,source=lock.txt,target=/lock.txt cp /lock.txt /installed

FROM ` + alpineECR + `
COPY --from=deps /installed /installed
`
	write("v1\n")
	buildWithStepCache(t, cache, ctxDir, dockerfile, true)
	got, progress := buildWithStepCache(t, cache, ctxDir, dockerfile, true)
	if n := strings.Count(progress, "CACHED"); n != 2 || strings.Contains(progress, "step cache off") {
		t.Errorf("%d units reused with an unchanged bind source, want 2:\n%s", n, progress)
	}
	if got["/installed"].Sum != sum("v1\n") {
		t.Errorf("/installed: %+v", got["/installed"])
	}

	write("v2\n")
	got, progress = buildWithStepCache(t, cache, ctxDir, dockerfile, true)
	if strings.Contains(progress, "CACHED") {
		t.Errorf("a changed bind source was served from the cache:\n%s", progress)
	}
	if got["/installed"].Sum != sum("v2\n") {
		t.Errorf("stale /installed after the bind source changed: %+v", got["/installed"])
	}
}

const remadeDockerfile = `FROM ` + alpineECR + `
RUN date +%s%N > /stamp
COPY note.txt /note.txt
RUN cp /stamp /copy
`

func stampedContext(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestBuild_StepCacheRefreshReplacesWhatLaterBuildsReuse(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := stampedContext(t)
	first, _ := buildWithStepCache(t, cache, ctxDir, remadeDockerfile, true)

	refreshed, progress := buildWithOptions(t, cache, remadeDockerfile, Options{ContextDir: ctxDir, RefreshStepCache: true})
	if strings.Contains(progress, "CACHED") {
		t.Fatalf("a refresh reused a kept step:\n%s", progress)
	}
	if refreshed["/stamp"].Sum == first["/stamp"].Sum {
		t.Fatal("the refresh did not run the RUN again")
	}

	after, progress := buildWithStepCache(t, cache, ctxDir, remadeDockerfile, true)
	if n := strings.Count(progress, "CACHED"); n != 3 {
		t.Errorf("%d units reused after the refresh, want 3:\n%s", n, progress)
	}
	if d := layerDifferences(refreshed, after); d != "" {
		t.Errorf("the build after a refresh is not the refreshed image:\n%s", d)
	}
}

func TestBuild_StepCacheNeverStacksALayerOnOneMadeAgain(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := stampedContext(t)
	first, _ := buildWithStepCache(t, cache, ctxDir, remadeDockerfile, true)

	store := StepCacheDir(cache)
	stamps, _ := filepath.Glob(filepath.Join(store, "*", "stamp"))
	if len(stamps) != 1 {
		t.Fatalf("layers holding /stamp: %v", stamps)
	}
	if !dropStepLayer(store, filepath.Base(filepath.Dir(stamps[0]))) {
		t.Fatal("the first layer was not dropped")
	}

	again, progress := buildWithStepCache(t, cache, ctxDir, remadeDockerfile, true)
	if strings.Contains(progress, "CACHED") {
		t.Errorf("a layer kept on top of the dropped one was reused:\n%s", progress)
	}
	if again["/stamp"].Sum == first["/stamp"].Sum {
		t.Fatal("the dropped step did not run again")
	}
	if again["/copy"].Sum != again["/stamp"].Sum {
		t.Errorf("/copy was not made from the new /stamp")
	}
}

func TestBuild_StepCacheTakesOverALayerThatLostItsID(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := stampedContext(t)
	buildWithStepCache(t, cache, ctxDir, remadeDockerfile, true)

	ids, _ := filepath.Glob(filepath.Join(StepCacheDir(cache), "*.id"))
	if len(ids) != 3 {
		t.Fatalf("ids of the kept layers: %v", ids)
	}
	for _, id := range ids {
		if err := os.Remove(id); err != nil {
			t.Fatal(err)
		}
	}

	_, progress := buildWithStepCache(t, cache, ctxDir, remadeDockerfile, true)
	if strings.Contains(progress, "CACHED") || strings.Contains(progress, "step cache off") {
		t.Errorf("a layer without its id must be made again and kept:\n%s", progress)
	}
	_, progress = buildWithStepCache(t, cache, ctxDir, remadeDockerfile, true)
	if n := strings.Count(progress, "CACHED"); n != 3 {
		t.Errorf("%d units reused once the layers were taken over, want 3:\n%s", n, progress)
	}
}
