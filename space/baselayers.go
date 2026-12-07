package space

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/containerd/containerd/v2/core/remotes"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

// BaseLayers is an image's own layers, ready to be reused as the bottom of an
// image built on it: compressed blobs, their diff_ids and the base history.
type BaseLayers struct {
	Layers  []ocispec.Descriptor
	DiffIDs []digest.Digest
	History []ocispec.History
}

const baseBlobsDir = "base-blobs"

// KeepBaseBlobs makes the image pulls under cacheRoot keep the manifest and
// compressed layers of what they extract, so an export reusing the base
// layers finds them on disk instead of downloading the base a second time.
// The store is capped at baseBlobsBudget: the blobs used least recently go
// first. Another build may prune a blob between the moment an export finds it
// and the moment it links it, so LinkBaseLayers fetches a vanished blob again.
func KeepBaseBlobs(cacheRoot string) error {
	store := filepath.Join(cacheRoot, baseBlobsDir)
	if err := os.MkdirAll(store, 0o755); err != nil {
		return err
	}
	return pruneBlobStore(store, baseBlobsBudget)
}

const baseBlobsBudget = 4 << 30

func pruneBlobStore(store string, budget int64) error {
	entries, err := os.ReadDir(store)
	if err != nil {
		return err
	}
	type blob struct {
		path string
		size int64
		used time.Time
	}
	var blobs []blob
	var total int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		blobs = append(blobs, blob{filepath.Join(store, e.Name()), info.Size(), info.ModTime()})
		total += info.Size()
	}
	sort.Slice(blobs, func(i, j int) bool { return blobs[i].used.Before(blobs[j].used) })
	for _, b := range blobs {
		if total <= budget {
			break
		}
		if err := os.Remove(b.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		total -= b.size
	}
	return nil
}

func markBlobUsed(path string) {
	now := time.Now()
	_ = os.Chtimes(path, now, now)
}

func keptBlobStore(cacheRoot string) string {
	store := filepath.Join(cacheRoot, baseBlobsDir)
	if fi, err := os.Stat(store); err == nil && fi.IsDir() {
		return store
	}
	return ""
}

// LinkBaseLayers puts the layers of the base image whose extracted rootfs is
// rootfs (cacheRoot/rootfs/<manifest digest>, as PrepareImageWithConfigFor
// returned it) into dstBlobs, and describes them. They are fetched by that
// digest, so they are the very image the build started from even when its tag
// has moved since, and kept under cacheRoot so the next build reuses them.
func LinkBaseLayers(ctx context.Context, cacheRoot, ref, rootfs, dstBlobs string) (BaseLayers, error) {
	manifestDigest := digest.NewDigestFromEncoded(digest.SHA256, filepath.Base(rootfs))
	if err := manifestDigest.Validate(); err != nil {
		return BaseLayers{}, fmt.Errorf("base rootfs %s is not named by a manifest digest", rootfs)
	}
	store := filepath.Join(cacheRoot, baseBlobsDir)
	if err := os.MkdirAll(store, 0o755); err != nil {
		return BaseLayers{}, err
	}
	var fetcher remotes.Fetcher
	manifestDesc := ocispec.Descriptor{Digest: manifestDigest}
	connect := func() error {
		if fetcher != nil {
			return nil
		}
		named := refRepository(ref)
		if named == "" {
			return fmt.Errorf("base %q: not a registry reference", ref)
		}
		resolver := newImageResolver(ctx)
		name, desc, err := resolver.Resolve(ctx, named+"@"+manifestDigest.String())
		if err != nil {
			return fmt.Errorf("resolve %s@%s: %w", named, manifestDigest, err)
		}
		manifestDesc = desc
		fetcher, err = resolver.Fetcher(ctx, name)
		return err
	}
	fetch := func(desc ocispec.Descriptor) (string, error) {
		path := filepath.Join(store, desc.Digest.Encoded())
		if _, err := os.Stat(path); err == nil {
			markBlobUsed(path)
			return path, nil
		}
		if err := connect(); err != nil {
			return "", err
		}
		if desc.Digest == manifestDigest {
			desc = manifestDesc
		}
		return path, fetchLayerBlob(ctx, fetcher, desc, path)
	}
	withBlob := func(desc ocispec.Descriptor, use func(path string) error) error {
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			var path string
			if path, err = fetch(desc); err != nil {
				return err
			}
			if err = use(path); !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return err
	}
	readJSON := func(desc ocispec.Descriptor, v any) error {
		return withBlob(desc, func(path string) error {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return json.Unmarshal(b, v)
		})
	}

	var manifest ocispec.Manifest
	if err := readJSON(manifestDesc, &manifest); err != nil {
		return BaseLayers{}, fmt.Errorf("base manifest: %w", err)
	}
	var config ocispec.Image
	if raw, err := os.ReadFile(filepath.Join(cacheRoot, "configs", manifestDigest.Encoded()+".json")); err == nil && digest.FromBytes(raw) == manifest.Config.Digest {
		if err := json.Unmarshal(raw, &config); err != nil {
			return BaseLayers{}, fmt.Errorf("base config: %w", err)
		}
	} else if err := readJSON(manifest.Config, &config); err != nil {
		return BaseLayers{}, fmt.Errorf("base config: %w", err)
	}
	if len(config.RootFS.DiffIDs) != len(manifest.Layers) {
		return BaseLayers{}, fmt.Errorf("base %s: %d layers but %d diff_ids", ref, len(manifest.Layers), len(config.RootFS.DiffIDs))
	}
	out := BaseLayers{DiffIDs: config.RootFS.DiffIDs, History: config.History}
	for _, l := range manifest.Layers {
		mt, err := ociLayerMediaType(l.MediaType)
		if err != nil {
			return BaseLayers{}, fmt.Errorf("base %s: %w", ref, err)
		}
		err = withBlob(l, func(path string) error {
			return linkOrCopy(path, filepath.Join(dstBlobs, l.Digest.Encoded()))
		})
		if err != nil {
			return BaseLayers{}, fmt.Errorf("base layer %s: %w", l.Digest.Encoded(), err)
		}
		out.Layers = append(out.Layers, ocispec.Descriptor{MediaType: mt, Digest: l.Digest, Size: l.Size})
	}
	return out, nil
}

// ociLayerMediaType names a base layer the way an OCI manifest does. Docker's
// gzip layer is byte for byte an OCI gzip layer; anything this build cannot
// carry over (a foreign layer, an unknown compression) is refused.
func ociLayerMediaType(mt string) (string, error) {
	switch mt {
	case ocispec.MediaTypeImageLayerGzip, "application/vnd.docker.image.rootfs.diff.tar.gzip":
		return ocispec.MediaTypeImageLayerGzip, nil
	case ocispec.MediaTypeImageLayerZstd:
		return mt, nil
	case ocispec.MediaTypeImageLayer, "application/vnd.docker.image.rootfs.diff.tar":
		return ocispec.MediaTypeImageLayer, nil
	}
	return "", fmt.Errorf("layer media type %q cannot be reused", mt)
}

func linkOrCopy(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	if err := os.Link(src, dst); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrExist) {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		tmp := dst + ".part"
		out, err := os.Create(tmp)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			os.Remove(tmp)
			return err
		}
		if err := out.Close(); err != nil {
			os.Remove(tmp)
			return err
		}
		return os.Rename(tmp, dst)
	}
	return nil
}
