//go:build linux

package imagebuild

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
	"github.com/lalternativefabrique/sklp/space/embed"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
)

const edgeDockerfile = `ARG ALPINE=3.20
FROM public.ecr.aws/docker/library/alpine:${ALPINE} AS a
RUN echo stage-a > /from-stage
FROM a AS b
RUN echo stage-b > /from-stage
FROM b
ARG ALPINE
ENV BUILT_FROM=${ALPINE} COMBO=pre-${ALPINE}-post
RUN apk add --no-cache libcap-utils
RUN mkdir -p /data && mv /from-stage /data/from-stage
RUN rm -rf /etc/apk/keys && rm /etc/motd
RUN rm -rf /etc/profile.d && mkdir /etc/profile.d && touch /etc/profile.d/only-new
RUN mv /etc/udhcpc /etc/udhcpc-renamed
RUN chmod 0600 /etc/issue && chown 1234:1234 /etc/hostname
RUN ln /etc/passwd /data/passwd-hardlink
RUN cd /data && echo a > hard-a && ln hard-a hard-b && ln -s hard-a link \
 && cp /bin/busybox suid && chmod u+s suid && cp /bin/busybox capbin && setcap cap_net_bind_service=+ep capbin \
 && mkfifo fifo && touch "éàü-日本-🚀.txt" "a file with spaces" "$(printf 'x%.0s' $(seq 255))" \
 && truncate -s 64M sparse && mkdir empty
RUN echo "$COMBO" > /data/env
COPY . /ctx/
COPY --chown=1234:1234 script.sh /ctx/owned.sh
COPY --chown=daemon script.sh /ctx/named.sh
COPY --chown=1234:1234 --chmod=0750 sub /ctx/subdir
COPY --chmod=0600 script.sh /ctx/mode.sh
RUN mkdir -p /owned && chown 1234:1234 /owned && chmod 0755 /owned
COPY --from=a /from-stage /owned/new/dir/from-a
COPY sub /owned/ctx-sub
WORKDIR /owned/work
WORKDIR /srv/deep/work/dir
USER 1234:1234
`

type layerEntry struct {
	Type     byte
	Mode     int64
	UID, GID int
	Size     int64
	Sum      string
	Symlink  string
	Xattrs   string
	Group    string
}

func TestBuild_OverlayMatchesCopy(t *testing.T) {
	skipUnlessRuncE2E(t)
	if runnerbuild.NestedUserns() {
		t.Skip("nested in a user namespace: the build always copies there")
	}
	df, err := parse.Parse(edgeDockerfile)
	if err != nil {
		t.Fatal(err)
	}
	ctxDir := writeEdgeContext(t)
	cache := os.Getenv("SKLP_IMAGEBUILD_TEST_CACHE")
	if cache == "" {
		cache = t.TempDir()
		t.Cleanup(func() { removeBuildDir(t, cache) })
	}
	slirp, err := embed.ExtractSlirp(cache)
	if err != nil {
		t.Fatalf("slirp4netns unavailable (run `go generate ./space/embed/`): %v", err)
	}
	runner := runnerbuild.RuncStepRunner{CacheRoot: cache, SlirpBin: slirp, Stdout: os.Stderr, Stderr: os.Stderr}

	overlay := buildAndExport(t, cache, df, ctxDir, runner, true)
	copied := buildAndExport(t, cache, df, ctxDir, copyOnlyRunner{runner}, false)

	var diffs []string
	for name, o := range overlay {
		c, ok := copied[name]
		switch {
		case !ok:
			diffs = append(diffs, "only in overlay: "+name)
		case o != c:
			diffs = append(diffs, fmt.Sprintf("%s:\n    overlay %+v\n    copy    %+v", name, o, c))
		}
	}
	for name := range copied {
		if _, ok := overlay[name]; !ok {
			diffs = append(diffs, "only in copy: "+name)
		}
	}
	sort.Strings(diffs)
	if len(diffs) > 0 {
		t.Errorf("overlay and copy exports differ in %d entries:\n%s", len(diffs), strings.Join(diffs, "\n"))
	}

	assertEdgeLayer(t, overlay)
}

type copyOnlyRunner struct{ runnerbuild.StepRunner }

type holderKillingRunner struct {
	runnerbuild.RuncStepRunner
	killed *bool
}

func (r holderKillingRunner) InNamespaceOf(pid int) runnerbuild.StepRunner {
	return holderKiller{StepRunner: r.RuncStepRunner.InNamespaceOf(pid), pid: pid, killed: r.killed}
}

type holderKiller struct {
	runnerbuild.StepRunner
	pid    int
	killed *bool
}

func (k holderKiller) Exec(ctx context.Context, rootfs string, runs []string) error {
	if !*k.killed {
		*k.killed = true
		_ = syscall.Kill(k.pid, syscall.SIGKILL)
		time.Sleep(200 * time.Millisecond)
	}
	return k.StepRunner.Exec(ctx, rootfs, runs)
}

func (k holderKiller) WithStage(env []string, mounts []runnerbuild.CacheMount) runnerbuild.StepRunner {
	k.StepRunner = k.StepRunner.WithStage(env, mounts)
	return k
}

func TestBuild_LostHolderRebuildsWithCopies(t *testing.T) {
	skipUnlessRuncE2E(t)
	if runnerbuild.NestedUserns() {
		t.Skip("nested in a user namespace: no holder to lose")
	}
	df, err := parse.Parse("FROM public.ecr.aws/docker/library/alpine:3.20 AS a\nRUN echo a > /a\nFROM a\nRUN echo b > /b\nCOPY --from=a /a /copied-a\n")
	if err != nil {
		t.Fatal(err)
	}
	cache := os.Getenv("SKLP_IMAGEBUILD_TEST_CACHE")
	if cache == "" {
		cache = t.TempDir()
		t.Cleanup(func() { removeBuildDir(t, cache) })
	}
	slirp, err := embed.ExtractSlirp(cache)
	if err != nil {
		t.Fatalf("slirp4netns unavailable (run `go generate ./space/embed/`): %v", err)
	}
	killed := false
	runner := holderKillingRunner{RuncStepRunner: runnerbuild.RuncStepRunner{CacheRoot: cache, SlirpBin: slirp, Stdout: os.Stderr, Stderr: os.Stderr}, killed: &killed}
	var progress strings.Builder
	work := filepath.Join(cache, "work", fmt.Sprintf("lost-%d", time.Now().UnixNano()))
	t.Cleanup(func() { removeBuildDir(t, work) })
	res, err := Build(context.Background(), cache, filepath.Join(work, "stages"), df, Options{ContextDir: t.TempDir(), Progress: &progress}, runner)
	if err != nil {
		t.Fatalf("a lost holder must not fail the build: %v\nprogress:\n%s", err, progress.String())
	}
	defer res.Close()
	if !killed {
		t.Fatalf("the test never killed the holder, progress:\n%s", progress.String())
	}
	if res.EnterPID() != 0 {
		t.Error("the rebuild must not report a holder")
	}
	if !strings.Contains(progress.String(), "overlay holder lost") {
		t.Errorf("the fallback must be reported, progress:\n%s", progress.String())
	}
	for _, f := range []string{"a", "b", "copied-a"} {
		if _, err := os.Stat(filepath.Join(res.Rootfs, f)); err != nil {
			t.Errorf("rebuilt rootfs lacks /%s: %v", f, err)
		}
	}
}

func writeEdgeContext(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		".dockerignore": "secret.txt\n*.tmp\n",
		"secret.txt":    "must-not-ship\n",
		"junk.tmp":      "x\n",
		"script.sh":     "#!/bin/sh\necho bind-ok\n",
		"sub/inner.txt": "inner\n",
	}
	for name, body := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func buildAndExport(t *testing.T, cache string, df *parse.Dockerfile, ctxDir string, steps runnerbuild.StepRunner, wantOverlay bool) map[string]layerEntry {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	work := filepath.Join(cache, "work", fmt.Sprintf("equiv-%v-%d", wantOverlay, time.Now().UnixNano()))
	t.Cleanup(func() { removeBuildDir(t, work) })
	var progress strings.Builder
	res, err := Build(ctx, cache, filepath.Join(work, "stages"), df, Options{ContextDir: ctxDir, CacheDir: filepath.Join(work, "runcache"), NoStepCache: true, Progress: io.MultiWriter(os.Stderr, &progress)}, steps)
	if err != nil {
		t.Fatalf("build (overlay=%v): %v", wantOverlay, err)
	}
	defer res.Close()
	if got := res.EnterPID() > 0; got != wantOverlay {
		t.Fatalf("build used overlay=%v, want %v", got, wantOverlay)
	}
	if wantOverlay && strings.Contains(progress.String(), "overlay mount failed") {
		t.Fatalf("a stage fell back to copying its rootfs:\n%s", progress.String())
	}
	img, err := ExportImage(ctx, res, filepath.Join(work, "oci"))
	if err != nil {
		t.Fatalf("export (overlay=%v): %v", wantOverlay, err)
	}
	return readLayer(t, img)
}

func removeBuildDir(t *testing.T, dir string) {
	h, err := startStageHolder(context.Background())
	if err != nil {
		t.Logf("cleanup %s: %v", dir, err)
		return
	}
	defer h.close()
	if err := h.run(context.Background(), "rm", "-rf", dir); err != nil {
		t.Logf("cleanup %s: %v", dir, err)
	}
}

func readLayer(t *testing.T, img Image) map[string]layerEntry {
	t.Helper()
	blob := func(d string) []byte {
		b, err := os.ReadFile(filepath.Join(img.LayoutDir, "blobs", "sha256", strings.TrimPrefix(d, "sha256:")))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(blob(img.Manifest.Digest.String()), &m); err != nil {
		t.Fatal(err)
	}
	entries := map[string]layerEntry{}
	linkTo := map[string]string{}
	drop := func(p string, self bool) {
		for name := range entries {
			if (self && name == p) || strings.HasPrefix(name, strings.TrimSuffix(p, "/")+"/") {
				delete(entries, name)
				delete(linkTo, name)
			}
		}
	}
	for _, l := range m.Layers {
		f, err := os.Open(filepath.Join(img.LayoutDir, "blobs", "sha256", l.Digest.Encoded()))
		if err != nil {
			t.Fatal(err)
		}
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(gz)
		for {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			name := "/" + strings.Trim(strings.TrimPrefix(hdr.Name, "./"), "/")
			dir, file := filepath.Split(name)
			if file == ".wh..wh..opq" {
				drop(dir, false)
				continue
			}
			if strings.HasPrefix(file, ".wh.") {
				drop(filepath.Join(dir, strings.TrimPrefix(file, ".wh.")), true)
				continue
			}
			e := layerEntry{Type: hdr.Typeflag, Mode: hdr.Mode, UID: hdr.Uid, GID: hdr.Gid, Symlink: hdr.Linkname, Xattrs: xattrsOf(hdr)}
			delete(linkTo, name)
			switch hdr.Typeflag {
			case tar.TypeReg:
				h := sha256.New()
				n, err := io.Copy(h, tr)
				if err != nil {
					t.Fatal(err)
				}
				e.Size, e.Sum = n, hex.EncodeToString(h.Sum(nil))
			case tar.TypeLink:
				linkTo[name] = "/" + strings.Trim(strings.TrimPrefix(hdr.Linkname, "./"), "/")
				e.Symlink = ""
			case tar.TypeDir:
				e.Symlink = ""
			}
			entries[name] = e
		}
		f.Close()
	}
	groups := map[string][]string{}
	for name, target := range linkTo {
		groups[target] = append(groups[target], name)
	}
	for target, members := range groups {
		members = append(members, target)
		sort.Strings(members)
		group := strings.Join(members, "|")
		for _, m := range members {
			e := entries[m]
			if m != target {
				base := entries[target]
				e.Size, e.Sum = base.Size, base.Sum
			}
			e.Type, e.Group = tar.TypeReg, group
			entries[m] = e
		}
	}
	return entries
}

func xattrsOf(hdr *tar.Header) string {
	var kv []string
	for k, v := range hdr.PAXRecords {
		if strings.HasPrefix(k, "SCHILY.xattr.") {
			kv = append(kv, strings.TrimPrefix(k, "SCHILY.xattr.")+"="+hex.EncodeToString([]byte(v)))
		}
	}
	sort.Strings(kv)
	return strings.Join(kv, ",")
}

func assertEdgeLayer(t *testing.T, l map[string]layerEntry) {
	t.Helper()
	has := func(p string) bool { _, ok := l[p]; return ok }
	check := func(name string, ok bool) {
		t.Helper()
		if !ok {
			t.Errorf("edge case broken: %s", name)
		}
	}
	for p := range l {
		if strings.Contains(filepath.Base(p), ".wh.") {
			t.Errorf("overlay whiteout leaked into the layer: %s", p)
		}
	}
	check("deleted base file /etc/motd is gone", !has("/etc/motd"))
	check("deleted base dir /etc/apk/keys is gone", !has("/etc/apk/keys") && !has("/etc/apk/keys/"+"x"))
	var profileD []string
	for p := range l {
		if strings.HasPrefix(p, "/etc/profile.d/") {
			profileD = append(profileD, p)
		}
	}
	check("recreated dir only holds its new file: "+strings.Join(profileD, ","), len(profileD) == 1 && profileD[0] == "/etc/profile.d/only-new")
	check("renamed base dir", has("/etc/udhcpc-renamed") && !has("/etc/udhcpc"))
	check("chmod of a base file", l["/etc/issue"].Mode&0o777 == 0o600)
	check("chown of a base file", l["/etc/hostname"].UID == 1234 && l["/etc/hostname"].GID == 1234)
	check("hardlink to a base file", l["/data/passwd-hardlink"].Group != "" && l["/data/passwd-hardlink"].Group == l["/etc/passwd"].Group)
	check("hardlink pair", l["/data/hard-a"].Group != "" && l["/data/hard-a"].Group == l["/data/hard-b"].Group)
	check("symlink", l["/data/link"].Type == tar.TypeSymlink && l["/data/link"].Symlink == "hard-a")
	check("setuid bit", l["/data/suid"].Mode&04000 != 0)
	check("fifo", l["/data/fifo"].Type == tar.TypeFifo)
	check("unicode name", has("/data/éàü-日本-🚀.txt"))
	check("255-char name", has("/data/"+strings.Repeat("x", 255)))
	check("name with spaces", has("/data/a file with spaces"))
	check("sparse file size", l["/data/sparse"].Size == 64<<20)
	check("empty dir", l["/data/empty"].Type == tar.TypeDir)
	check("multi-stage FROM <stage> chain", l["/data/from-stage"].Sum == sha("stage-b\n"))
	check("ARG before FROM reaches ENV", l["/data/env"].Sum == sha("pre-3.20-post\n"))
	check(".dockerignore excludes secret.txt", !has("/ctx/secret.txt"))
	check(".dockerignore excludes *.tmp", !has("/ctx/junk.tmp"))
	check("file capability (security.capability xattr)", strings.Contains(l["/data/capbin"].Xattrs, "security.capability="))
	check("COPY --chown=uid:gid", l["/ctx/owned.sh"].UID == 1234 && l["/ctx/owned.sh"].GID == 1234)
	check("COPY --chown=<name> resolves in the stage and reuses the uid as gid", l["/ctx/named.sh"].UID == 2 && l["/ctx/named.sh"].GID == 2)
	check("COPY --chown on a created dir and its files", l["/ctx/subdir"].UID == 1234 && l["/ctx/subdir/inner.txt"].UID == 1234)
	check("COPY --chmod on a dir copy", l["/ctx/subdir/inner.txt"].Mode&0o777 == 0o750 && l["/ctx/subdir"].Mode&0o777 == 0o750)
	check("COPY --chmod on a file", l["/ctx/mode.sh"].Mode&0o777 == 0o600 && l["/ctx/mode.sh"].UID == 0)
	check("WORKDIR is created", l["/srv/deep/work/dir"].Type == tar.TypeDir)
	check("COPY --from creates dirs under a non-root-owned dir", l["/owned/new/dir/from-a"].Size == 8)
	check("COPY creates its dest under a non-root-owned dir", l["/owned/ctx-sub/inner.txt"].Type == tar.TypeReg)
	check("WORKDIR under a non-root-owned dir", l["/owned/work"].Type == tar.TypeDir)
}

func sha(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
