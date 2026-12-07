//go:build linux

package imagebuild

import (
	"strings"
	"testing"
)

func TestBuild_AFailingRunInAnAndListFailsTheBuild(t *testing.T) {
	cache := instructionsCache(t)
	_, err := buildInContext(t, cache, t.TempDir(), `FROM `+alpineECR+`
RUN false && echo "never printed"
RUN echo "second RUN still ran" > /second
`)
	if err == nil || !strings.Contains(err.Error(), "RUN exited 1") {
		t.Fatalf("RUN false && … must fail the build on that RUN, as with Docker: %v", err)
	}
}

func TestBuild_RunsDoNotShareShellState(t *testing.T) {
	cache := instructionsCache(t)
	img, err := buildInContext(t, cache, t.TempDir(), `FROM `+alpineECR+`
RUN export LEAKED=yes
RUN echo "LEAKED=$LEAKED" > /leak
RUN set -u
RUN echo "unset is ${NOT_SET}" > /unset
RUN false; echo "no set -e" > /nosete
`)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{"/leak": "LEAKED=\n", "/unset": "unset is \n", "/nosete": "no set -e\n"} {
		if img.layer[p].Sum != sum(want) {
			t.Errorf("%s: want %q, got %+v", p, want, img.layer[p])
		}
	}
}

func TestBuild_RunHonoursUser(t *testing.T) {
	cache := instructionsCache(t)
	img, err := buildInContext(t, cache, t.TempDir(), `FROM `+alpineECR+`
RUN adduser -D -u 1001 app && mkdir /app && chown app /app
USER app
WORKDIR /app
RUN id -u > uid && echo "$HOME" > home && touch owned
USER root
RUN id -u > /rootuid
`)
	if err != nil {
		t.Fatal(err)
	}
	l := img.layer
	if l["/app/uid"].Sum != sum("1001\n") || l["/app/uid"].UID != 1001 {
		t.Errorf("RUN after USER app: /app/uid = %+v, want 1001 written by uid 1001", l["/app/uid"])
	}
	if l["/app/home"].Sum != sum("/home/app\n") {
		t.Errorf("HOME for USER app: %+v, want /home/app", l["/app/home"])
	}
	if l["/app/owned"].UID != 1001 {
		t.Errorf("/app/owned uid %d, want 1001", l["/app/owned"].UID)
	}
	if l["/rootuid"].Sum != sum("0\n") {
		t.Errorf("USER root again: %+v", l["/rootuid"])
	}
}

func TestBuild_ExecFormAndShellNeedNoBinSh(t *testing.T) {
	cache := instructionsCache(t)
	img, err := buildInContext(t, cache, t.TempDir(), `FROM public.ecr.aws/docker/library/busybox:1.37-musl AS bb
FROM scratch
COPY --from=bb /bin/busybox /bin/busybox
SHELL ["/bin/busybox", "sh", "-c"]
RUN ["/bin/busybox", "mkdir", "/made-by-exec"]
RUN /bin/busybox echo "via SHELL" > /via-shell
`)
	if err != nil {
		if strings.Contains(err.Error(), "/bin/sh") {
			t.Fatalf("exec form and SHELL still need /bin/sh: %v", err)
		}
		t.Fatal(err)
	}
	if _, ok := img.layer["/made-by-exec"]; !ok {
		t.Error("exec-form RUN did not run")
	}
	if img.layer["/via-shell"].Sum != sum("via SHELL\n") {
		t.Errorf("/via-shell: %+v", img.layer["/via-shell"])
	}
}

func TestBuild_NonRootRunUsesItsOwnCaches(t *testing.T) {
	cache := instructionsCache(t)
	img, err := buildInContext(t, cache, t.TempDir(), `FROM `+alpineECR+`
RUN adduser -D -u 1001 app
USER app
WORKDIR /home/app
RUN echo "${npm_config_cache:-unset} ${GOCACHE:-unset}" > env
RUN --mount=type=cache,id=nonroot-own-cache,target=/home/app/.npm,uid=1001,gid=1001 touch .npm/written && stat -c '%u:%g %a' .npm > cache-owner
`)
	if err != nil {
		t.Fatalf("a non-root RUN must write its own uid=1001 cache mount: %v", err)
	}
	if got := img.layer["/home/app/env"]; got.Sum != sum("unset unset\n") {
		t.Errorf("non-root RUN was pointed at the /root caches: %+v", got)
	}
	if got := img.layer["/home/app/cache-owner"]; got.Sum != sum("1001:1001 755\n") {
		t.Errorf("cache mount owner: %+v, want 1001:1001 755", got)
	}
}

func TestBuild_RootRunKeepsTheStandardCachesWhateverItsGroups(t *testing.T) {
	cache := instructionsCache(t)
	img, err := buildInContext(t, cache, t.TempDir(), `FROM `+alpineECR+`
RUN echo "${npm_config_cache:-unset}" > /rootenv
`)
	if err != nil {
		t.Fatal(err)
	}
	if got := img.layer["/rootenv"]; got.Sum != sum("/root/.npm\n") {
		t.Errorf("root (a member of bin, sys, … in alpine's /etc/group) lost the standard npm cache: %+v", got)
	}
}
