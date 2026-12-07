package space

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

type layerEntry struct {
	name     string
	dir      bool
	uid, gid int
	body     string
}

func writeBlob(t *testing.T, blobs string, b []byte) digest.Digest {
	t.Helper()
	sum := sha256.Sum256(b)
	h := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(blobs, h), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return digest.NewDigestFromEncoded(digest.SHA256, h)
}

func writeLayout(t *testing.T, entries []layerEntry) (string, string) {
	t.Helper()
	layout := t.TempDir()
	blobs := filepath.Join(layout, "blobs", "sha256")
	os.MkdirAll(blobs, 0o755)
	var buf strings.Builder
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Uid: e.uid, Gid: e.gid, Mode: 0o644, Typeflag: tar.TypeReg, Size: int64(len(e.body))}
		if e.dir {
			h.Mode, h.Typeflag, h.Size = 0o755, tar.TypeDir, 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(e.body))
	}
	tw.Close()
	gz.Close()
	layer := writeBlob(t, blobs, []byte(buf.String()))
	manifest, _ := json.Marshal(ocispec.Manifest{Layers: []ocispec.Descriptor{{MediaType: ocispec.MediaTypeImageLayerGzip, Digest: layer}}})
	return layout, writeBlob(t, blobs, manifest).String()
}

func TestInstallLocalImageKeepsTheLayerOwners(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var applied string
	orig := applyOwnerList
	t.Cleanup(func() { applyOwnerList = orig })
	applyOwnerList = func(rootfs, list string) error {
		b, err := os.ReadFile(list)
		applied = string(b)
		return err
	}
	layout, manifest := writeLayout(t, []layerEntry{
		{name: "etc/", dir: true},
		{name: "etc/f", body: "x"},
		{name: "srv/", dir: true},
		{name: "srv/app/", dir: true, uid: 1001, gid: 1001},
		{name: "srv/app/data", uid: 1001, gid: 1001, body: "d"},
	})
	ref := "bench/app:t1"
	if LocalImageInstalled(ref) {
		t.Fatal("nothing installed yet")
	}
	root, _ := RuntimeCacheRoot()
	if err := InstallLocalImage(context.Background(), root, ref, layout, manifest, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if !LocalImageInstalled(ref) {
		t.Fatal("an installed image must be found")
	}
	rootfs := filepath.Join(root, "rootfs", strings.TrimPrefix(manifest, "sha256:"))
	if b, err := os.ReadFile(filepath.Join(rootfs, "srv/app/data")); err != nil || string(b) != "d" {
		t.Fatalf("layer content not installed: %q %v", b, err)
	}
	for _, want := range []string{"1001 1001 srv/app\n", "1001 1001 srv/app/data\n"} {
		if !strings.Contains(applied, want) {
			t.Errorf("owner list %q misses %q: a push: false image must keep the owners a pushed one has", applied, want)
		}
	}
	if strings.Contains(applied, "etc/f") {
		t.Errorf("root-owned entries need no owner change: %q", applied)
	}
	if err := os.RemoveAll(rootfs); err != nil {
		t.Fatal(err)
	}
	if LocalImageInstalled(ref) {
		t.Error("a ref whose rootfs was cleaned away is not installed")
	}
}
