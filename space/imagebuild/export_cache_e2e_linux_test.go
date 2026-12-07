//go:build linux

package imagebuild

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
	"github.com/lalternativefabrique/sklp/space/embed"
	"github.com/lalternativefabrique/sklp/space/runnerbuild"
	"github.com/lalternativefabrique/sklp/space/spacenet"
)

func exportWithStepCache(t *testing.T, cache, contextDir, dockerfile string) (Image, map[string]layerEntry) {
	t.Helper()
	df, err := parse.Parse(dockerfile)
	if err != nil {
		t.Fatal(err)
	}
	slirp, err := embed.ExtractSlirp(cache)
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(cache, "work", fmt.Sprintf("export-%d", time.Now().UnixNano()))
	t.Cleanup(func() { removeBuildDir(t, work) })
	runner := runnerbuild.RuncStepRunner{CacheRoot: cache, SlirpBin: slirp, Stdout: os.Stderr, Stderr: os.Stderr}
	var progress strings.Builder
	opts := Options{ContextDir: contextDir, CacheDir: filepath.Join(cache, "runcache"), Progress: &progress}
	res, err := Build(context.Background(), cache, filepath.Join(work, "stages"), df, opts, runner)
	if err != nil {
		t.Fatalf("build: %v\n%s", err, progress.String())
	}
	defer res.Close()
	img, err := ExportImage(context.Background(), res, filepath.Join(work, "oci"))
	if err != nil {
		t.Fatalf("export: %v\n%s", err, progress.String())
	}
	return img, readLayer(t, img)
}

const exportReuseDockerfile = `FROM ` + alpineECR + ` AS build
COPY input.txt /input.txt
RUN tr a-z A-Z < /input.txt > /upper.txt

FROM ` + alpineECR + `
RUN mkdir /app && date +%s%N > /app/stamp
COPY --from=build /upper.txt /app/
COPY code.txt /app/
CMD ["cat", "/app/code.txt"]
`

func TestExportImage_ReusesTheExportOfAnUnchangedBuild(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := writeTree(t, map[string]string{"input.txt": "hello\n", "code.txt": "v1\n"})

	first, firstLayer := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)
	if first.Reused {
		t.Fatal("the first build of these steps reused an export")
	}
	second, secondLayer := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)
	if !second.Reused {
		t.Fatal("an unchanged build exported its image again")
	}
	if second.Manifest.Digest != first.Manifest.Digest || second.DiffID != first.DiffID || string(second.ConfigJSON) != string(first.ConfigJSON) || second.BaseLayers != first.BaseLayers {
		t.Errorf("the reused export describes another image: %s vs %s", second.Manifest.Digest, first.Manifest.Digest)
	}
	if d := layerDifferences(firstLayer, secondLayer); d != "" {
		t.Errorf("the reused layout holds another layer:\n%s", d)
	}
	for _, name := range []string{"oci-layout", "index.json"} {
		a, errA := os.ReadFile(filepath.Join(first.LayoutDir, name))
		b, errB := os.ReadFile(filepath.Join(second.LayoutDir, name))
		if errA != nil || errB != nil || string(a) != string(b) {
			t.Errorf("%s differs in the reused layout (%v, %v)", name, errA, errB)
		}
	}
}

func TestExportImage_ExportsAgainWhenTheBuildChanged(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := writeTree(t, map[string]string{"input.txt": "hello\n", "code.txt": "v1\n"})
	first, _ := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)

	t.Run("a source", func(t *testing.T) {
		changed := writeTree(t, map[string]string{"input.txt": "hello\n", "code.txt": "v2\n"})
		img, layer := exportWithStepCache(t, cache, changed, exportReuseDockerfile)
		if img.Reused {
			t.Fatal("a build with a changed source reused the export of the old one")
		}
		if img.Manifest.Digest == first.Manifest.Digest {
			t.Error("a changed source gives the same manifest")
		}
		if layer["/app/code.txt"].Size != 3 {
			t.Errorf("code.txt in the image: %+v", layer["/app/code.txt"])
		}
	})

	t.Run("an instruction that only changes the config", func(t *testing.T) {
		dockerfile := strings.Replace(exportReuseDockerfile, `CMD ["cat", "/app/code.txt"]`, `CMD ["cat", "/app/upper.txt"]`, 1)
		img, _ := exportWithStepCache(t, cache, ctxDir, dockerfile)
		if img.Reused {
			t.Fatal("a build with another CMD reused the export of the old one")
		}
		if !strings.Contains(string(img.ConfigJSON), "/app/upper.txt") {
			t.Errorf("the config kept the old CMD: %s", img.ConfigJSON)
		}
	})
}

func TestExportImage_ExportsAgainWhenAStepRanAgain(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := writeTree(t, map[string]string{"input.txt": "hello\n", "code.txt": "v1\n"})
	first, firstLayer := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)

	store := StepCacheDir(cache)
	entries, err := os.ReadDir(store)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == exportsDir {
			continue
		}
		if err := spacenet.RemoveAllAsRoot(filepath.Join(store, e.Name())); err != nil {
			t.Fatal(err)
		}
	}

	second, secondLayer := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)
	if second.Reused {
		t.Fatal("a build whose steps ran again reused the export made from the old steps")
	}
	if firstLayer["/app/stamp"].Sum == secondLayer["/app/stamp"].Sum {
		t.Fatal("the step did not run again, the test proves nothing")
	}
	if second.Manifest.Digest == first.Manifest.Digest {
		t.Error("the image of the steps that ran again has the old manifest")
	}

	third, thirdLayer := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)
	if !third.Reused || third.Manifest.Digest != second.Manifest.Digest {
		t.Errorf("the next unchanged build did not reuse the new export: reused=%v %s vs %s", third.Reused, third.Manifest.Digest, second.Manifest.Digest)
	}
	if thirdLayer["/app/stamp"].Sum != secondLayer["/app/stamp"].Sum {
		t.Error("the reused export is not the one of the steps that ran last")
	}
}

func TestExportImage_ExportsAgainWhenTheKeptExportLostABlob(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := writeTree(t, map[string]string{"input.txt": "hello\n", "code.txt": "v1\n"})
	first, _ := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)

	lost, err := filepath.Glob(filepath.Join(StepCacheDir(cache), exportsDir, "*", "layout", "blobs", "sha256", first.Manifest.Digest.Encoded()))
	if err != nil || len(lost) != 1 {
		t.Fatalf("kept manifest blobs: %v, %v", lost, err)
	}
	if err := os.Remove(lost[0]); err != nil {
		t.Fatal(err)
	}

	second, layer := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)
	if second.Reused {
		t.Fatal("a kept export without its manifest was reused")
	}
	if err := checkLayout(second.LayoutDir, second.Manifest); err != nil {
		t.Errorf("the export made after the failed reuse is not a whole layout: %v", err)
	}
	if layer["/app/code.txt"].Size != 3 {
		t.Errorf("code.txt in the image: %+v", layer["/app/code.txt"])
	}
	third, _ := exportWithStepCache(t, cache, ctxDir, exportReuseDockerfile)
	if !third.Reused || third.Manifest.Digest != second.Manifest.Digest {
		t.Errorf("the next build did not reuse the repaired export: reused=%v", third.Reused)
	}
}
