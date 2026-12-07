//go:build linux

package imagebuild

import (
	"archive/tar"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	linkScanEnv    = "SKLP_IMAGEBUILD_LINKSCAN"
	linkScanLayers = "SKLP_IMAGEBUILD_LINKSCAN_LAYERS"
)

// MaybeRunLinkScan turns this process into the hardlink scanner the export
// re-execs inside the stage holder, then exits. A no-op otherwise; it must run
// before any other work in main.
func MaybeRunLinkScan() {
	merged := os.Getenv(linkScanEnv)
	if merged == "" {
		return
	}
	layers := filepath.SplitList(os.Getenv(linkScanLayers))
	if err := scanLinkGroups(merged, layers, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// scanLinkGroups writes "<key>\t./<path>\n" for every multiply-linked file of
// merged, keyed by the layer that holds it and its inode there. Overlayfs
// reports a copied-up file under its lower inode while a link made to it
// afterwards shows the upper one, so tar on the merged view splits the pair.
func scanLinkGroups(merged string, layers []string, out io.Writer) error {
	w := bufio.NewWriter(out)
	err := filepath.WalkDir(merged, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Nlink < 2 {
			return nil
		}
		rel, _ := filepath.Rel(merged, p)
		if strings.ContainsAny(rel, "\t\n") {
			return nil
		}
		for i, l := range layers {
			var ls syscall.Stat_t
			if err := syscall.Lstat(filepath.Join(l, rel), &ls); err == nil {
				_, err = fmt.Fprintf(w, "%d:%d\t./%s\n", i, ls.Ino, rel)
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return w.Flush()
}

func linkGroups(ctx context.Context, h *stageHolder, merged string, layers []string) (map[string]string, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := commandInUserns(ctx, h, self)
	cmd.Env = append(os.Environ(), linkScanEnv+"="+merged, linkScanLayers+"="+strings.Join(layers, string(filepath.ListSeparator)))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("scan hardlinks: %w: %s%s", err, strings.TrimSpace(stderr.String()), holderNote(h))
	}
	groups := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if key, path, ok := strings.Cut(line, "\t"); ok {
			groups[path] = key
		}
	}
	return groups, nil
}

// relinkTar copies a tar stream, turning the later members of each hardlink
// group back into links to the first one.
func relinkTar(src io.Reader, dst io.Writer, groups map[string]string) error {
	tr := tar.NewReader(src)
	tw := tar.NewWriter(dst)
	first := map[string]string{}
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return tw.Close()
		}
		if err != nil {
			return err
		}
		if key, ok := groups[hdr.Name]; ok && hdr.Typeflag == tar.TypeReg {
			if target, seen := first[key]; seen {
				hdr.Typeflag = tar.TypeLink
				hdr.Linkname = target
				hdr.Size = 0
			} else {
				first[key] = hdr.Name
			}
		}
		hdr.Format = tar.FormatUnknown
		if err := tw.WriteHeader(hdr); err != nil {
			return fmt.Errorf("%s: %w", hdr.Name, err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := io.Copy(tw, tr); err != nil {
				return err
			}
		}
	}
}

// needsRelink reports whether some group is split: two of its paths would
// not be tied by tar, i.e. they belong to one real inode but more than one
// group member exists. Groups of a single path need nothing.
func needsRelink(groups map[string]string) bool {
	count := map[string]int{}
	for _, key := range groups {
		count[key]++
		if count[key] > 1 {
			return true
		}
	}
	return false
}
