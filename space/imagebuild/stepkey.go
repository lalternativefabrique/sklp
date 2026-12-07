package imagebuild

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
)

type stepState struct {
	Parent    string
	User      string
	Workdir   string
	Env       []string
	BuildArgs map[string]string
}

// stepLayerFormat is part of every key: bump it when a change to the builder
// makes the layers earlier versions kept wrong to reuse.
const stepLayerFormat = "1"

func baseStepKey(baseManifestDigest, platform string) string {
	h := sha256.New()
	putField(h, "base")
	putField(h, stepLayerFormat)
	putField(h, baseManifestDigest)
	putField(h, platform)
	return hex.EncodeToString(h.Sum(nil))
}

func stepKey(st stepState, in parse.Instruction, sources string) string {
	h := sha256.New()
	putField(h, "step")
	putField(h, st.Parent)
	putField(h, st.User)
	putField(h, st.Workdir)
	env := append([]string{}, st.Env...)
	sort.Strings(env)
	putList(h, env)
	args := make([]string, 0, len(st.BuildArgs))
	for k, v := range st.BuildArgs {
		args = append(args, k+"="+v)
	}
	sort.Strings(args)
	putList(h, args)
	putField(h, string(in.Op))
	putField(h, in.Args)
	putCount(h, len(in.Heredocs))
	for _, doc := range in.Heredocs {
		putField(h, doc.Name)
		putField(h, doc.Body)
		putField(h, fmt.Sprint(doc.Expand))
	}
	putField(h, sources)
	return hex.EncodeToString(h.Sum(nil))
}

// contextSourcesDigest hashes what a COPY or ADD of srcs from the build context
// would read: the same glob expansion and the same .dockerignore filtering as
// the copy, and for each entry its path, type, permissions, owner and content
// or link target. Modification times stay out, as a fresh checkout changes them.
func contextSourcesDigest(root string, srcs []string, ig *parse.Ignorer) (string, error) {
	h := sha256.New()
	putCount(h, len(srcs))
	for _, src := range srcs {
		putField(h, src)
		matches, err := filepath.Glob(filepath.Join(root, src))
		if err != nil {
			return "", fmt.Errorf("source %q: %w", src, err)
		}
		if len(matches) == 0 {
			return "", fmt.Errorf("source %q: %w", src, fs.ErrNotExist)
		}
		putCount(h, len(matches))
		for _, match := range matches {
			if err := hashSourceTree(h, root, match, ig); err != nil {
				return "", err
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashSourceTree(h hash.Hash, root, match string, ig *parse.Ignorer) error {
	walked := match
	if fi, err := os.Stat(match); err == nil && fi.IsDir() {
		resolved, err := filepath.EvalSymlinks(match)
		if err != nil {
			return err
		}
		walked = resolved
	}
	return filepath.WalkDir(walked, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		inner, err := filepath.Rel(walked, p)
		if err != nil {
			return err
		}
		rel, inContext := sourceRel(root, filepath.Join(match, inner))
		if inContext && ig != nil && ig.Ignored(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		putField(h, rel)
		putField(h, (info.Mode() &^ fs.ModePerm).Type().String())
		putField(h, fmt.Sprintf("%o", info.Mode()&(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky)))
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			putField(h, fmt.Sprintf("%d:%d", st.Uid, st.Gid))
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			putField(h, target)
		case info.Mode().IsRegular():
			sum, err := fileSum(p)
			if err != nil {
				return err
			}
			putField(h, sum)
		}
		return nil
	})
}

func sourceRel(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(p), false
	}
	return filepath.ToSlash(rel), true
}

func fileSum(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func putField(h hash.Hash, s string) {
	putCount(h, len(s))
	io.WriteString(h, s)
}

func putList(h hash.Hash, items []string) {
	putCount(h, len(items))
	for _, it := range items {
		putField(h, it)
	}
}

func putCount(h hash.Hash, n int) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n))
	h.Write(b[:])
}
