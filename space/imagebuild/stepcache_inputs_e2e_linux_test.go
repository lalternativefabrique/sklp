//go:build linux

package imagebuild

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const ownUnit = "RUN --mount=type=cache,target=/tmp/unit "

const layerEdgesDockerfile = `FROM ` + alpineECR + `
RUN apk add --no-cache libcap attr coreutils
` + ownUnit + `mkdir -p /d/keep /d/gone /d/moved && echo aaaa > /d/a && echo bbbb > /d/b && echo cccc > /d/c && ln /d/a /d/hl && ln -s a /d/sl && echo x > /d/gone/f && echo k > /d/keep/k && echo m > /d/moved/m && cp /bin/busybox /d/bb && touch -d '2001-01-01' /d/a /d/b
` + ownUnit + `setcap cap_net_bind_service+ep /d/bb
` + ownUnit + `setfattr -n user.note -v 1 /d/b
` + ownUnit + `printf 'zzzz\n' | dd of=/d/a conv=notrunc 2>/dev/null && touch -d '2001-01-01' /d/a
` + ownUnit + `rm -rf /d/gone && mkdir /d/gone && echo y > /d/gone/g
` + ownUnit + `rm /d/sl && echo file > /d/sl
` + ownUnit + `rm -rf /d/keep && echo nowfile > /d/keep
` + ownUnit + `mv /d/moved /d/renamed
` + ownUnit + `ln /d/c /d/c-link
` + ownUnit + `chown 1000:1000 /d/b && chmod 4755 /d/b
` + ownUnit + `rm -rf /usr/share/apk /d/hl
COPY code.txt /d/
`

func TestBuild_StepCacheKeepsWhatEachLayerDidToTheOnesBelow(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := writeTree(t, map[string]string{"code.txt": "v1\n"})

	want, _ := buildWithStepCache(t, cache, ctxDir, layerEdgesDockerfile, false)
	cold, coldLog := buildWithStepCache(t, cache, ctxDir, layerEdgesDockerfile, true)
	if d := layerDifferences(want, cold); d != "" {
		t.Errorf("the build that fills the cache differs from an uncached build:\n%s\n%s", d, coldLog)
	}
	warm, warmLog := buildWithStepCache(t, cache, ctxDir, layerEdgesDockerfile, true)
	if d := layerDifferences(want, warm); d != "" {
		t.Errorf("the build served from the cache differs from an uncached build:\n%s\n%s", d, warmLog)
	}
	if got := strings.Count(warmLog, "CACHED"); got != 13 {
		t.Errorf("%d units served from the cache, want 13\n%s", got, warmLog)
	}
	if strings.Contains(coldLog+warmLog, "step cache off") {
		t.Errorf("the cache turned off:\n%s\n%s", coldLog, warmLog)
	}
	if want["/d/bb"].Xattrs == "" {
		t.Error("the reference image lost the file capability set on /d/bb")
	}
}

const splitLinkDockerfile = `FROM ` + alpineECR + `
` + ownUnit + `mkdir /d && echo cccc > /d/c && ln /d/c /d/c-link
` + ownUnit + `chown 1000:1000 /d/c && chmod 4755 /d/c
`

// Overlay copies a file up into the layer that changes it, which leaves its
// other names in the layer below untouched: Docker gives the same image.
func TestBuild_StepCacheSplitsAHardlinkChangedInALaterLayerAsDockerDoes(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := writeTree(t, map[string]string{"unused.txt": ""})

	for _, run := range []string{"filling the cache", "served from the cache"} {
		img, log := buildWithStepCache(t, cache, ctxDir, splitLinkDockerfile, true)
		changed, other := img["/d/c"], img["/d/c-link"]
		if changed.UID != 1000 || changed.Mode&0o7777 != 0o4755 {
			t.Errorf("%s: /d/c is %d mode %o, want 1000 mode 4755\n%s", run, changed.UID, changed.Mode&0o7777, log)
		}
		if other.UID != 0 || other.Mode&0o7777 != 0o644 || other.Sum != changed.Sum {
			t.Errorf("%s: /d/c-link is %d mode %o sum %s, want the content of /d/c with owner 0 and mode 644\n%s", run, other.UID, other.Mode&0o7777, other.Sum, log)
		}
	}
}

const stampedDockerfile = `FROM ` + alpineECR + `
ARG FLAVOUR=plain
COPY src/ /src/
RUN <<EOF
echo first > /heredoc
EOF
RUN date +%s%N > /stamp
`

func TestBuild_StepCacheRunsAgainOnlyWhenAnInputChanged(t *testing.T) {
	cache := instructionsCache(t)
	files := map[string]string{"src/a.txt": "one", "src/b.log": "log", ".dockerignore": "src/b.log\n"}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name      string
		change    func(t *testing.T, ctxDir string) string
		runsAgain bool
	}{
		{"nothing", func(*testing.T, string) string { return stampedDockerfile }, false},
		{"a source touched", func(t *testing.T, dir string) string {
			now := time.Now()
			if err := os.Chtimes(filepath.Join(dir, "src/a.txt"), now, now); err != nil {
				t.Fatal(err)
			}
			return stampedDockerfile
		}, false},
		{"an ignored file rewritten", func(t *testing.T, dir string) string {
			if err := os.WriteFile(filepath.Join(dir, "src/b.log"), []byte("more log"), 0o644); err != nil {
				t.Fatal(err)
			}
			return stampedDockerfile
		}, false},
		{"a source rewritten with its size and date kept", func(t *testing.T, dir string) string {
			p := filepath.Join(dir, "src/a.txt")
			if err := os.WriteFile(p, []byte("eno"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
			return stampedDockerfile
		}, true},
		{"a source made executable", func(t *testing.T, dir string) string {
			if err := os.Chmod(filepath.Join(dir, "src/a.txt"), 0o755); err != nil {
				t.Fatal(err)
			}
			return stampedDockerfile
		}, true},
		{"a file no longer ignored", func(t *testing.T, dir string) string {
			if err := os.WriteFile(filepath.Join(dir, ".dockerignore"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			return stampedDockerfile
		}, true},
		{"the heredoc body", func(*testing.T, string) string {
			return strings.Replace(stampedDockerfile, "echo first", "echo second", 1)
		}, true},
		{"the default of an ARG no command names", func(*testing.T, string) string {
			return strings.Replace(stampedDockerfile, "FLAVOUR=plain", "FLAVOUR=spicy", 1)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctxDir := writeTree(t, files)
			if err := os.Chtimes(filepath.Join(ctxDir, "src/a.txt"), old, old); err != nil {
				t.Fatal(err)
			}
			before, _ := buildWithStepCache(t, cache, ctxDir, stampedDockerfile, true)
			dockerfile := tc.change(t, ctxDir)
			after, log := buildWithStepCache(t, cache, ctxDir, dockerfile, true)
			if before["/stamp"].Sum == "" {
				t.Fatalf("no /stamp in the image: %v", before)
			}
			if ranAgain := before["/stamp"].Sum != after["/stamp"].Sum; ranAgain != tc.runsAgain {
				t.Errorf("ran again = %v, want %v\n%s", ranAgain, tc.runsAgain, log)
			}
			want, _ := buildWithStepCache(t, cache, ctxDir, dockerfile, false)
			delete(want, "/stamp")
			delete(after, "/stamp")
			if d := layerDifferences(want, after); d != "" {
				t.Errorf("the image differs from an uncached build:\n%s\n%s", d, log)
			}
		})
	}
}
