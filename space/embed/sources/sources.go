// Package sources fetches and packs the source archives of the embedded
// helper binaries.
package sources

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sync/errgroup"

	"github.com/lalternativefabrique/sklp/space/embed/meta"
	"github.com/lalternativefabrique/sklp/space/embed/pinned"
)

// Fetch downloads every pinned source archive under embedDir and returns the
// directory holding them.
func Fetch(embedDir string) (string, error) {
	dir := filepath.Join(embedDir, "sources", "archives")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	var g errgroup.Group
	g.SetLimit(4)
	for _, s := range meta.Sources {
		g.Go(func() error {
			if _, err := pinned.Ensure(filepath.Join(dir, s.Name), s.URL, s.SHA256, 0o644); err != nil {
				return fmt.Errorf("%s: %w", s.Name, err)
			}
			return nil
		})
	}
	return dir, g.Wait()
}

// WriteTar packs the archives of dir listed in srcs, grouped by helper. The
// output depends only on their content.
func WriteTar(w io.Writer, dir string, srcs []meta.Source) error {
	tw := tar.NewWriter(w)
	for _, s := range srcs {
		if err := addFile(tw, filepath.Join(dir, s.Name), s.For+"/"+s.Name); err != nil {
			return err
		}
	}
	return tw.Close()
}

func addFile(tw *tar.Writer, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: st.Size(), Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}
