//go:build linux

package imagebuild

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
	"github.com/lalternativefabrique/sklp/space/embed"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

const alpineECR = "public.ecr.aws/docker/library/alpine:3.20"

type builtImage struct {
	image  Image
	layer  map[string]layerEntry
	config struct {
		Config struct {
			Labels       map[string]string
			Healthcheck  *parse.Healthcheck
			Cmd          []string
			Volumes      map[string]struct{}
			ExposedPorts map[string]struct{}
			StopSignal   string
			OnBuild      []string
			User         string
			Env          []string
			WorkingDir   string
		} `json:"config"`
	}
}

func buildForTest(t *testing.T, cache, dockerfile string) builtImage {
	t.Helper()
	img, err := buildInContext(t, cache, t.TempDir(), dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func buildInContext(t *testing.T, cache, contextDir, dockerfile string) (builtImage, error) {
	t.Helper()
	df, err := parse.Parse(dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	slirp, err := embed.ExtractSlirp(cache)
	if err != nil {
		t.Fatalf("slirp4netns unavailable (run `go generate ./space/embed/`): %v", err)
	}
	work := filepath.Join(cache, "work", fmt.Sprintf("instr-%d", time.Now().UnixNano()))
	t.Cleanup(func() { removeBuildDir(t, work) })
	runner := runnerbuild.RuncStepRunner{CacheRoot: cache, SlirpBin: slirp, Stdout: os.Stderr, Stderr: os.Stderr}
	var progress strings.Builder
	res, err := Build(context.Background(), cache, filepath.Join(work, "stages"), df, Options{ContextDir: contextDir, CacheDir: filepath.Join(cache, "runcache"), NoStepCache: true, Progress: &progress}, runner)
	if err != nil {
		return builtImage{}, fmt.Errorf("build: %w\n%s", err, progress.String())
	}
	defer res.Close()
	if strings.Contains(progress.String(), "overlay mount failed") {
		t.Fatalf("a stage fell back to copying:\n%s", progress.String())
	}
	img, err := ExportImage(context.Background(), res, filepath.Join(work, "oci"))
	if err != nil {
		t.Fatal(err)
	}
	var out builtImage
	out.image = img
	out.layer = readLayer(t, img)
	if err := json.Unmarshal(img.ConfigJSON, &out.config); err != nil {
		t.Fatal(err)
	}
	return out, nil
}

func instructionsCache(t *testing.T) string {
	skipUnlessRuncE2E(t)
	if runnerbuild.NestedUserns() {
		t.Skip("nested in a user namespace")
	}
	cache := os.Getenv("SKLP_IMAGEBUILD_TEST_CACHE")
	if cache == "" {
		cache = t.TempDir()
		t.Cleanup(func() { removeBuildDir(t, cache) })
	}
	return cache
}

func TestBuild_PublicDockerfileInstructions(t *testing.T) {
	cache := instructionsCache(t)
	stamp := fmt.Sprint(time.Now().UnixNano())
	df := `FROM ` + alpineECR + ` AS tools
LABEL from.tools=yes
HEALTHCHECK --interval=7s CMD true
RUN echo tool > /tool
FROM scratch AS bare
COPY --from=tools /tool /tool
FROM tools AS inherits
FROM ` + alpineECR + `
COPY --from=public.ecr.aws/docker/library/busybox:1.37-musl /bin/busybox /opt/busybox
COPY --from=bare /tool /from-scratch-tool
COPY --from=inherits /tool /from-inherits
RUN --mount=type=cache,id=probe-` + stamp + `,target=/var/cache/probe n=$(cat /var/cache/probe/n 2>/dev/null || echo 0); echo $((n+1)) > /var/cache/probe/n; echo $n > /seen
LABEL org.opencontainers.image.source=https://example.test/repo version="1.2 beta"
HEALTHCHECK --interval=30s --retries=2 CMD ["wget","-q","http://localhost"]
`
	first := buildForTest(t, cache, df)
	l := first.layer
	check := func(name string, ok bool) {
		t.Helper()
		if !ok {
			t.Errorf("%s", name)
		}
	}
	check("COPY --from=<image> brings the file", l["/opt/busybox"].Size > 100_000)
	check("FROM scratch stage builds and is copied from", l["/from-scratch-tool"].Size == 5)
	check("FROM <stage> inheriting a stage", l["/from-inherits"].Size == 5)
	check("cache mount contents stay out of the image", l["/var/cache/probe/n"].Type == 0)
	check("first run sees an empty cache", l["/seen"].Size == 2)
	labels := first.config.Config.Labels
	check("LABEL pairs, quoted values", labels["version"] == "1.2 beta" && labels["org.opencontainers.image.source"] == "https://example.test/repo")
	check("labels of other stages do not leak", labels["from.tools"] == "")
	want := &parse.Healthcheck{Test: []string{"CMD", "wget", "-q", "http://localhost"}, Interval: 30 * time.Second, Retries: 2}
	check(fmt.Sprintf("HEALTHCHECK in config, got %+v", first.config.Config.Healthcheck), reflect.DeepEqual(first.config.Config.Healthcheck, want))

	second := buildForTest(t, cache, df)
	check("the cache mount persists across builds", second.layer["/seen"].Sum != first.layer["/seen"].Sum)
}

func TestBuild_ScratchFinalStageInheritsNothing(t *testing.T) {
	cache := instructionsCache(t)
	img := buildForTest(t, cache, `FROM `+alpineECR+` AS b
LABEL inherited=yes
HEALTHCHECK CMD true
RUN echo hi > /hi
FROM b AS child
FROM scratch
COPY --from=child /hi /hi
LABEL x=y
`)
	var files []string
	for p, e := range img.layer {
		if e.Type != '5' {
			files = append(files, p)
		}
	}
	if !reflect.DeepEqual(files, []string{"/hi"}) {
		t.Errorf("a scratch image holds only what was copied, got %v", files)
	}
	if got := img.config.Config.Labels; !reflect.DeepEqual(got, map[string]string{"x": "y"}) {
		t.Errorf("scratch starts with no labels, got %v", got)
	}
	if img.config.Config.Healthcheck != nil {
		t.Errorf("scratch starts with no healthcheck, got %+v", img.config.Config.Healthcheck)
	}
}

func TestBuild_StageChildInheritsLabelsAndHealthcheck(t *testing.T) {
	cache := instructionsCache(t)
	img := buildForTest(t, cache, `FROM `+alpineECR+` AS b
LABEL inherited=yes
HEALTHCHECK --retries=4 CMD true
FROM b
LABEL own=1
`)
	if got := img.config.Config.Labels; got["inherited"] != "yes" || got["own"] != "1" {
		t.Errorf("FROM <stage> keeps the stage's labels, got %v", got)
	}
	if h := img.config.Config.Healthcheck; h == nil || h.Retries != 4 {
		t.Errorf("FROM <stage> keeps the stage's healthcheck, got %+v", h)
	}
}

func TestBuild_VolumeStopSignalOnbuildAndBaseInheritance(t *testing.T) {
	cache := instructionsCache(t)
	img := buildForTest(t, cache, `FROM public.ecr.aws/docker/library/redis:7-alpine AS b
VOLUME /extra
STOPSIGNAL SIGINT
FROM b
VOLUME ["/logs"]
EXPOSE 8080
ONBUILD RUN echo later
`)
	c := img.config.Config
	if want := map[string]struct{}{"/data": {}, "/extra": {}, "/logs": {}}; !reflect.DeepEqual(c.Volumes, want) {
		t.Errorf("volumes from the base image, the stage and this stage, got %v", c.Volumes)
	}
	if want := map[string]struct{}{"6379/tcp": {}, "8080/tcp": {}}; !reflect.DeepEqual(c.ExposedPorts, want) {
		t.Errorf("exposed ports keep the base image's, got %v", c.ExposedPorts)
	}
	if c.StopSignal != "SIGINT" {
		t.Errorf("STOPSIGNAL passes to a child stage, got %q", c.StopSignal)
	}
	if !reflect.DeepEqual(c.OnBuild, []string{"RUN echo later"}) {
		t.Errorf("ONBUILD is recorded, got %v", c.OnBuild)
	}
}
