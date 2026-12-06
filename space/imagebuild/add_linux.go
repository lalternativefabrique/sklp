//go:build linux

package imagebuild

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
)

func expandHeredocs(docs []parse.Heredoc, vars parse.Vars, declared map[string]bool, expand func(string, parse.Vars, map[string]bool) string) []parse.Heredoc {
	if len(docs) == 0 {
		return nil
	}
	out := make([]parse.Heredoc, len(docs))
	for i, d := range docs {
		if d.Expand {
			d.Body = expand(d.Body, vars, declared)
		}
		out[i] = d
	}
	return out
}

// runCommand turns a RUN body into the shell snippet the step runner batches:
// an exec form runs without a shell, a heredoc-only RUN runs its body as a
// script, and anything else runs under the stage's SHELL.
func runCommand(cmd string, docs []parse.Heredoc, shell []string) string {
	if argv, ok := parse.ExecForm(cmd); ok {
		return quoteArgv(argv)
	}
	if len(shell) == 0 {
		shell = parse.DefaultShell
	}
	if name, ok := parse.HeredocSource(strings.TrimSpace(cmd)); ok && len(docs) == 1 && docs[0].Name == name && !strings.ContainsAny(strings.TrimSpace(cmd), " \t") {
		body := docs[0].Body
		if strings.HasPrefix(body, "#!") {
			return "(f=$(mktemp) && printf %s " + shellQuoteArg(body) + ` > "$f" && chmod 700 "$f" && if "$f"; then rm -f "$f"; else c=$?; rm -f "$f"; exit $c; fi)`
		}
		return quoteArgv(append(slices.Clone(shell), body))
	}
	full := cmd
	for _, d := range docs {
		full += "\n" + d.Body + d.Name
	}
	if slices.Equal(shell, parse.DefaultShell) {
		return full
	}
	return quoteArgv(append(slices.Clone(shell), full))
}

func quoteArgv(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = shellQuoteArg(a)
	}
	return strings.Join(q, " ")
}

func writeHeredoc(dir, name string, docs []parse.Heredoc) (string, error) {
	for _, d := range docs {
		if d.Name == name {
			p := filepath.Join(dir, name)
			return p, os.WriteFile(p, []byte(d.Body), 0o644)
		}
	}
	return "", fmt.Errorf("heredoc <<%s has no body", name)
}

func isRemote(src string) bool {
	return strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") || strings.HasPrefix(src, "git@")
}

// download fetches an ADD URL the way Docker does: the file keeps the URL's
// base name, mode 0600 and the server's Last-Modified time, and is never
// unpacked.
func download(ctx context.Context, src, checksum, dir string) (string, error) {
	u, err := url.Parse(src)
	if err != nil {
		return "", fmt.Errorf("ADD %s: %w", src, err)
	}
	if strings.HasPrefix(src, "git@") || strings.HasSuffix(u.Path, ".git") {
		return "", fmt.Errorf("ADD %s: git sources are not supported", src)
	}
	var want []byte
	if checksum != "" {
		algo, sum, _ := strings.Cut(checksum, ":")
		if want, err = hex.DecodeString(sum); algo != "sha256" || err != nil || len(want) != sha256.Size {
			return "", fmt.Errorf("ADD --checksum=%s: only sha256:<hex> is supported", checksum)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("ADD %s: %w", src, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("ADD %s: %s", src, resp.Status)
	}
	name := path.Base(u.Path)
	if name == "/" || name == "." {
		name = "download"
	}
	p := filepath.Join(dir, name)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("ADD %s: %w", src, err)
	}
	if want != nil && !bytes.Equal(h.Sum(nil), want) {
		return "", fmt.Errorf("ADD %s: checksum mismatch, got sha256:%x", src, h.Sum(nil))
	}
	if t, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		_ = os.Chtimes(p, time.Now(), t)
	}
	return p, nil
}

// isTarArchive reports whether ADD unpacks p: a tar, plain or compressed with
// gzip, bzip2, xz or zstd.
func isTarArchive(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	br := bufio.NewReader(f)
	head, _ := br.Peek(6)
	var r io.Reader = br
	switch {
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		gz, err := gzip.NewReader(br)
		if err != nil {
			return false
		}
		r = gz
	case bytes.HasPrefix(head, []byte("BZh")):
		r = bzip2.NewReader(br)
	case bytes.HasPrefix(head, []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}), bytes.HasPrefix(head, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		return true
	}
	block := make([]byte, 512)
	if _, err := io.ReadFull(r, block); err != nil {
		return false
	}
	return string(block[257:262]) == "ustar"
}

func ignoredFile(root, p string, ig *parse.Ignorer) bool {
	if ig == nil {
		return false
	}
	rel, ok := contextRel(root, p)
	return ok && ig.Ignored(rel)
}

// extractArchive unpacks src into dst as the build's root, keeping the
// archive's owners, and returns the top-level paths it wrote.
func extractArchive(fs stageFS, src, dst string) ([]string, error) {
	out, err := exec.Command("tar", "-t", "-f", src).Output()
	if err != nil {
		return nil, fmt.Errorf("list archive: %w", err)
	}
	if err := fs.mkdirAll(dst); err != nil {
		return nil, err
	}
	if err := fs.run("tar", "-x", "--numeric-owner", "-f", src, "-C", dst); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var paths []string
	for _, l := range strings.Split(string(out), "\n") {
		top, _, _ := strings.Cut(strings.TrimPrefix(l, "./"), "/")
		if top == "" || top == "." || seen[top] {
			continue
		}
		seen[top] = true
		paths = append(paths, filepath.Join(dst, top))
	}
	return paths, nil
}
