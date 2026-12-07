//go:build linux

package imagebuild

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lalternativefabrique/sklp/space"
)

func TestLinkBaseLayers_ReusesWhatThePullKept(t *testing.T) {
	cache := instructionsCache(t)
	if err := space.KeepBaseBlobs(cache); err != nil {
		t.Fatal(err)
	}
	rootfs, _, err := space.PrepareImageWithConfigFor(context.Background(), cache, alpineECR, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	base, err := space.LinkBaseLayers(context.Background(), cache, "127.0.0.1:1/unreachable/alpine:3.20", rootfs, dst)
	if err != nil {
		t.Fatalf("the export went back to the registry for a base the pull had just downloaded: %v", err)
	}
	if len(base.Layers) == 0 || len(base.DiffIDs) != len(base.Layers) {
		t.Fatalf("%d layers, %d diff_ids", len(base.Layers), len(base.DiffIDs))
	}
	for _, l := range base.Layers {
		if _, err := os.Stat(filepath.Join(dst, l.Digest.Encoded())); err != nil {
			t.Errorf("layer %s not linked: %v", l.Digest, err)
		}
	}
}

func TestLinkBaseLayers_FetchesAgainWhatThePruneTook(t *testing.T) {
	cache := instructionsCache(t)
	if err := space.KeepBaseBlobs(cache); err != nil {
		t.Fatal(err)
	}
	rootfs, _, err := space.PrepareImageWithConfigFor(context.Background(), cache, alpineECR, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(cache, "base-blobs")
	kept, err := os.ReadDir(store)
	if err != nil || len(kept) == 0 {
		t.Fatalf("the pull kept nothing in %s: %v", store, err)
	}
	for _, e := range kept {
		if err := os.Remove(filepath.Join(store, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	dst := t.TempDir()
	base, err := space.LinkBaseLayers(context.Background(), cache, alpineECR, rootfs, dst)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range base.Layers {
		if _, err := os.Stat(filepath.Join(dst, l.Digest.Encoded())); err != nil {
			t.Errorf("layer %s not linked: %v", l.Digest, err)
		}
	}
}
