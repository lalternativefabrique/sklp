//go:build linux

package imagebuild

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

func layerNames(t *testing.T, img Image, d string) []string {
	t.Helper()
	f, err := os.Open(filepath.Join(img.LayoutDir, "blobs", "sha256", strings.TrimPrefix(d, "sha256:")))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, "/"+strings.Trim(strings.TrimPrefix(hdr.Name, "./"), "/"))
	}
}

func TestBuild_ExportReusesTheBaseLayersAndAddsOnlyTheChanges(t *testing.T) {
	cache := instructionsCache(t)
	img := buildForTest(t, cache, `FROM `+alpineECR+`
RUN echo new > /new && rm /etc/motd && mkdir /d && echo a > /d/a && ln /d/a /d/b
RUN adduser -D -u 1001 app && mkdir /srv/data && chown app:app /srv/data
`)
	if img.image.BaseLayers == 0 {
		t.Fatalf("exported as one layer: %s", img.image.SingleLayerReason)
	}
	raw, err := os.ReadFile(filepath.Join(img.image.LayoutDir, "blobs", "sha256", img.image.Manifest.Digest.Encoded()))
	if err != nil {
		t.Fatal(err)
	}
	var m ocispec.Manifest
	json.Unmarshal(raw, &m)
	var cfg ocispec.Image
	json.Unmarshal(img.image.ConfigJSON, &cfg)
	if len(m.Layers) != img.image.BaseLayers+1 || len(cfg.RootFS.DiffIDs) != len(m.Layers) {
		t.Fatalf("%d layers, %d diff_ids, %d reused from the base", len(m.Layers), len(cfg.RootFS.DiffIDs), img.image.BaseLayers)
	}

	delta := strings.Join(layerNames(t, img.image, m.Layers[len(m.Layers)-1].Digest.String()), " ")
	for _, want := range []string{"/new", "/etc/.wh.motd", "/d/a", "/srv/data"} {
		if !strings.Contains(" "+delta+" ", " "+want+" ") {
			t.Errorf("the built layer misses %s: %s", want, delta)
		}
	}
	if strings.Contains(delta, "/bin/busybox") {
		t.Errorf("the built layer carries the base's own files again: %s", delta)
	}

	l := img.layer
	if _, ok := l["/etc/motd"]; ok {
		t.Error("/etc/motd removed by a RUN is still in the image")
	}
	if _, ok := l["/bin/busybox"]; !ok {
		t.Error("/bin/busybox from the base layer is missing from the image")
	}
	if l["/new"].Sum != sum("new\n") || l["/srv/data"].UID != 1001 {
		t.Errorf("/new %+v, /srv/data %+v", l["/new"], l["/srv/data"])
	}
	if l["/d/a"].Group == "" || l["/d/a"].Group != l["/d/b"].Group {
		t.Errorf("hardlinks split: %+v %+v", l["/d/a"], l["/d/b"])
	}
}

func TestBuild_ScratchImageStaysOneLayer(t *testing.T) {
	cache := instructionsCache(t)
	img := buildForTest(t, cache, `FROM `+alpineECR+` AS b
RUN echo x > /x
FROM scratch
COPY --from=b /x /x
`)
	if img.image.BaseLayers != 0 || img.image.SingleLayerReason != "" {
		t.Errorf("scratch: %d base layers, reason %q", img.image.BaseLayers, img.image.SingleLayerReason)
	}
	if img.layer["/x"].Sum != sum("x\n") {
		t.Errorf("/x: %+v", img.layer["/x"])
	}
}
