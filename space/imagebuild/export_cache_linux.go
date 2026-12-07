//go:build linux

package imagebuild

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	digest "github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

const (
	exportsDir      = "exports"
	exportsBudget   = 4 << 30
	exportFormat    = "1"
	exportStaleTemp = time.Hour
)

type keptExport struct {
	Manifest   ocispec.Descriptor
	DiffID     digest.Digest
	ConfigJSON []byte
	BaseLayers int
}

// exportDir is where the export of this build is kept, or "" when the build
// cannot be named by its steps.
func (r Result) exportDir() string {
	if r.kept == nil || r.key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{"export", exportFormat, r.key, os.Getenv("SOURCE_DATE_EPOCH")}, "\x00")))
	return filepath.Join(r.kept.dir, exportsDir, hex.EncodeToString(sum[:]))
}

// reusableExport says whether the image a previous build exported under the
// same steps is this build's image. A step that ran again may have produced
// other content than the one the kept export was made from.
func (r Result) reusableExport() bool {
	return r.exportDir() != "" && !r.kept.ran
}

func reuseExport(dir, layoutDir string) (Image, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "image.json"))
	if err != nil {
		return Image{}, err
	}
	var kept keptExport
	if err := json.Unmarshal(raw, &kept); err != nil {
		return Image{}, err
	}
	if err := linkTree(filepath.Join(dir, "layout"), layoutDir); err != nil {
		return Image{}, err
	}
	if err := checkLayout(layoutDir, kept.Manifest); err != nil {
		return Image{}, err
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
	return Image{
		LayoutDir:  layoutDir,
		Manifest:   kept.Manifest,
		DiffID:     kept.DiffID,
		ConfigJSON: kept.ConfigJSON,
		BaseLayers: kept.BaseLayers,
		Reused:     true,
	}, nil
}

// checkLayout verifies layoutDir itself, not the kept entry it was linked
// from: another build may replace that entry while this one links it.
func checkLayout(layoutDir string, want ocispec.Descriptor) error {
	blobs := filepath.Join(layoutDir, "blobs", "sha256")
	manifestJSON, err := os.ReadFile(filepath.Join(blobs, want.Digest.Encoded()))
	if err != nil {
		return err
	}
	if digest.FromBytes(manifestJSON) != want.Digest {
		return fmt.Errorf("manifest %s does not match its digest", want.Digest.Encoded())
	}
	var manifest ocispec.Manifest
	if err := json.Unmarshal(manifestJSON, &manifest); err != nil {
		return err
	}
	for _, d := range append([]ocispec.Descriptor{manifest.Config}, manifest.Layers...) {
		fi, err := os.Stat(filepath.Join(blobs, d.Digest.Encoded()))
		if err != nil {
			return err
		}
		if fi.Size() != d.Size {
			return fmt.Errorf("blob %s is %d bytes, want %d", d.Digest.Encoded(), fi.Size(), d.Size)
		}
	}
	indexJSON, err := os.ReadFile(filepath.Join(layoutDir, "index.json"))
	if err != nil {
		return err
	}
	var index ocispec.Index
	if err := json.Unmarshal(indexJSON, &index); err != nil {
		return err
	}
	if len(index.Manifests) != 1 || index.Manifests[0].Digest != want.Digest {
		return fmt.Errorf("index.json does not name manifest %s", want.Digest.Encoded())
	}
	if _, err := os.Stat(filepath.Join(layoutDir, "oci-layout")); err != nil {
		return err
	}
	return nil
}

func keepExport(dir string, img Image) error {
	root := filepath.Dir(dir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(root, filepath.Base(dir)+".tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := linkTree(img.LayoutDir, filepath.Join(tmp, "layout")); err != nil {
		return err
	}
	raw, err := json.Marshal(keptExport{Manifest: img.Manifest, DiffID: img.DiffID, ConfigJSON: img.ConfigJSON, BaseLayers: img.BaseLayers})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "image.json"), raw, 0o644); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		return err
	}
	pruneExports(root, exportsBudget)
	return nil
}

func pruneExports(root string, budget int64) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type export struct {
		path string
		size int64
		used time.Time
	}
	var exports []export
	var total int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() {
			continue
		}
		path := filepath.Join(root, e.Name())
		if strings.Contains(e.Name(), ".tmp-") {
			if time.Since(info.ModTime()) > exportStaleTemp {
				_ = os.RemoveAll(path)
			}
			continue
		}
		size := treeSize(path)
		exports = append(exports, export{path, size, info.ModTime()})
		total += size
	}
	sort.Slice(exports, func(i, j int) bool { return exports[i].used.Before(exports[j].used) })
	for _, e := range exports {
		if total <= budget {
			return
		}
		if os.RemoveAll(e.path) == nil {
			total -= e.size
		}
	}
}

func treeSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			n += info.Size()
		}
		return nil
	})
	return n
}

func linkTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return linkOrCopyFile(p, target)
	})
}

func linkOrCopyFile(src, dst string) error {
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
