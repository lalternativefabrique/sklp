//go:build linux

package imagebuild

import (
	"archive/tar"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/containerd/containerd/v2/pkg/archive"
)

const (
	layerDiffLower = "SKLP_IMAGEBUILD_LAYERDIFF_LOWER"
	layerDiffUpper = "SKLP_IMAGEBUILD_LAYERDIFF_UPPER"
)

// MaybeRunLayerDiff turns this process into the layer differ the export
// re-execs inside the stage holder, then exits. A no-op otherwise; it must run
// before any other work in main.
func MaybeRunLayerDiff() {
	lower := os.Getenv(layerDiffLower)
	if lower == "" {
		return
	}
	w := bufio.NewWriterSize(os.Stdout, 1<<20)
	err := archive.WriteDiff(context.Background(), w, lower, os.Getenv(layerDiffUpper))
	if err == nil {
		err = w.Flush()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// layerDiff writes the OCI layer that turns lower into upper, deletions as
// whiteouts, read from inside the holder where both trees keep their owners.
func layerDiff(ctx context.Context, h *stageHolder, lower, upper string, dst io.Writer) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := commandInUserns(ctx, h, self)
	cmd.Env = append(os.Environ(), layerDiffLower+"="+lower, layerDiffUpper+"="+upper)
	cmd.Stdout = dst
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("diff against the base: %w: %s%s", err, strings.TrimSpace(stderr.String()), holderNote(h))
	}
	return nil
}

// completeLinkGroups copies a diff layer, tying the members of each hardlink
// group it carries to the first one, then adding as links the members the
// diff left out. A RUN that links a new name to a base file changes no
// metadata of that file, so the diff holds the new name alone and, applied on
// the base layers, it would be a separate copy instead of the same file.
func completeLinkGroups(src io.Reader, dst io.Writer, groups map[string]string) error {
	members := map[string][]string{}
	for p, key := range groups {
		members[key] = append(members[key], p)
	}
	tr := tar.NewReader(src)
	tw := tar.NewWriter(dst)
	first := map[string]*tar.Header{}
	written := map[string]bool{}
	var order []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(hdr.Name, "/")
		written[name] = true
		key, grouped := groups[name]
		if grouped && (hdr.Typeflag == tar.TypeReg || hdr.Typeflag == tar.TypeLink) {
			if head, seen := first[key]; seen {
				hdr.Typeflag, hdr.Linkname, hdr.Size = tar.TypeLink, head.Name, 0
			} else if hdr.Typeflag == tar.TypeReg {
				h := *hdr
				first[key] = &h
				order = append(order, key)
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
	for _, key := range order {
		head := first[key]
		names := members[key]
		sort.Strings(names)
		for _, p := range names {
			if written[p] {
				continue
			}
			link := &tar.Header{Typeflag: tar.TypeLink, Name: p, Linkname: head.Name, Mode: head.Mode, Uid: head.Uid, Gid: head.Gid, ModTime: head.ModTime}
			if err := tw.WriteHeader(link); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		}
	}
	return tw.Close()
}

func holderNote(h *stageHolder) string {
	if h == nil {
		return ""
	}
	return h.exitNote()
}
