//go:build linux

package imagebuild

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
	"github.com/lalternativefabrique/sklp/space"
	"github.com/lalternativefabrique/sklp/space/spacenet"
	"golang.org/x/sys/unix"
)

const (
	stepCacheDir    = "stepcache"
	stepCacheBudget = 8 << 30
)

// StepCacheDir is where builds under cacheRoot keep the layers of their steps.
func StepCacheDir(cacheRoot string) string { return filepath.Join(cacheRoot, stepCacheDir) }

// roomForLayer says whether one more kept layer still fits in lowerdir=.
func (c *stepCache) roomForLayer() bool {
	dir, name := filepath.Dir(c.raw), filepath.Base(c.raw)
	n := len("lowerdir=") + len(lowerLinkName(name, len(c.lowers)))
	for i, l := range c.lowers {
		if filepath.Dir(l) == dir {
			n += 1 + len(filepath.Base(l))
		} else {
			n += 1 + len(lowerLinkName(name, i+1))
		}
	}
	return n <= overlayOptionMax
}

// stepStore is the build-wide side of the step cache: where the layers live
// and which of them this build stacked, held against pruning until release.
type stepStore struct {
	dir   string
	locks []*os.File
	ran   bool
}

func openStepStore(cacheRoot string) (*stepStore, error) {
	dir := StepCacheDir(cacheRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	pruneStepStore(dir, stepCacheBudget)
	return &stepStore{dir: dir}, nil
}

func (s *stepStore) release() {
	if s == nil {
		return
	}
	for _, f := range s.locks {
		_ = f.Close()
	}
	s.locks = nil
}

func (s *stepStore) layer(key string) string { return filepath.Join(s.dir, key) }

// hold takes the shared lock that keeps a layer from being pruned, and gives
// the id of the layer when it is there.
func (s *stepStore) hold(key string) (held *os.File, id string, err error) {
	f, err := lockStepLayer(s.layer(key)+".lock", unix.LOCK_SH)
	if err != nil {
		return nil, "", err
	}
	s.locks = append(s.locks, f)
	if fi, err := os.Stat(s.layer(key)); err != nil || !fi.IsDir() {
		return f, "", nil
	}
	raw, err := os.ReadFile(s.layer(key) + ".id")
	if err != nil {
		return f, "", nil
	}
	now := time.Now()
	_ = os.Chtimes(s.layer(key)+".size", now, now)
	return f, strings.TrimSpace(string(raw)), nil
}

// claim makes this build the one that keeps the layer of key, under id. It is
// refused while another build keeps or has stacked that layer. replace takes
// over a layer already kept; what a build that died left, a layer without its
// id included, is always taken over.
func (s *stepStore) claim(key string, held *os.File, id string, replace bool) bool {
	path := s.layer(key)
	_, layerErr := os.Stat(path)
	_, idErr := os.Stat(path + ".id")
	switch {
	case os.IsNotExist(layerErr):
		if f, err := os.OpenFile(path+".id", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
			_, werr := f.WriteString(id + "\n")
			return f.Close() == nil && werr == nil
		}
	case idErr == nil && !replace:
		return false
	}
	// flock converts a lock by dropping it first, so a prune can take the key
	// while the lock is on its way to exclusive or back to shared: the claim
	// only stands once the shared lock is back on the file still at the path,
	// with the id still ours.
	claimed := false
	if unix.Flock(int(held.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil {
		_ = os.Remove(path + ".size")
		claimed = spacenet.RemoveAllAsRoot(path) == nil && os.WriteFile(path+".id", []byte(id+"\n"), 0o644) == nil
	}
	if unix.Flock(int(held.Fd()), unix.LOCK_SH) != nil || !claimed {
		return false
	}
	mine, herr := held.Stat()
	current, cerr := os.Stat(path + ".lock")
	raw, rerr := os.ReadFile(path + ".id")
	return herr == nil && cerr == nil && rerr == nil && os.SameFile(mine, current) && strings.TrimSpace(string(raw)) == id
}

func (s *stepStore) unclaim(key string) {
	_ = os.Remove(s.layer(key) + ".id")
	_ = os.Remove(s.layer(key) + ".size")
}

func newLayerID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// lockStepLayer locks the file at path. A prune unlinks the lock file of the
// layer it drops, so a lock taken on a file no longer at path protects nothing
// and is taken again on the file that replaced it.
func lockStepLayer(path string, how int) (*os.File, error) {
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		if err := unix.Flock(int(f.Fd()), how); err != nil {
			f.Close()
			return nil, err
		}
		held, herr := f.Stat()
		current, cerr := os.Stat(path)
		if herr == nil && cerr == nil && os.SameFile(held, current) {
			return f, nil
		}
		f.Close()
	}
}

func pruneStepStore(dir string, budget int64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type layer struct {
		key  string
		size int64
		used time.Time
	}
	var layers []layer
	var total int64
	for _, e := range entries {
		key, ok := strings.CutSuffix(e.Name(), ".size")
		if !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		raw, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		size, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		layers = append(layers, layer{key, size, info.ModTime()})
		total += size
	}
	dropOrphanLocks(dir, entries)
	sort.Slice(layers, func(i, j int) bool { return layers[i].used.Before(layers[j].used) })
	for _, l := range layers {
		if total <= budget {
			return
		}
		if dropStepLayer(dir, l.key) {
			total -= l.size
		}
	}
}

// dropOrphanLocks removes the lock files of layers no build ever kept: a unit
// that failed leaves its lock behind with nothing to prune it by.
func dropOrphanLocks(dir string, entries []os.DirEntry) {
	for _, e := range entries {
		key, ok := strings.CutSuffix(e.Name(), ".lock")
		if !ok {
			continue
		}
		path := filepath.Join(dir, key)
		if _, err := os.Lstat(path + ".size"); err == nil {
			continue
		}
		f, err := lockStepLayer(path+".lock", unix.LOCK_EX|unix.LOCK_NB)
		if err != nil {
			continue
		}
		if _, err := os.Lstat(path); os.IsNotExist(err) {
			_ = os.Remove(path + ".id")
			_ = os.Remove(path + ".lock")
		}
		f.Close()
	}
}

func dropStepLayer(dir, key string) bool {
	path := filepath.Join(dir, key)
	f, err := lockStepLayer(path+".lock", unix.LOCK_EX|unix.LOCK_NB)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := spacenet.RemoveAllAsRoot(path); err != nil {
		return false
	}
	_ = os.Remove(path + ".size")
	_ = os.Remove(path + ".id")
	_ = os.Remove(path + ".lock")
	return true
}

// stepCache follows one stage. Each unit of work the build runs in one go (a
// batch of RUNs, a RUN with mounts, a COPY or an ADD) writes into its own
// overlay upper; once done the upper is kept under the key of the instructions
// that led to it and stacked as a lower layer. A later build reaching the same
// key stacks the kept layer instead of running the unit.
//
// A layer is a diff against the layers under it, so it is only reused on top
// of the very layers it was made on: below records the id of the last layer
// stacked, and is part of the name every later layer is kept under. A layer
// made again, after a prune or a refresh, thereby orphans what was kept on top
// of the one it replaces.
type stepCache struct {
	store   *stepStore
	h       *stageHolder
	raw     string
	upper   string
	work    string
	lowers  []string
	uppers  int
	key     string
	below   string
	off     bool
	refresh bool
	opts    Options
}

func newStepCache(store *stepStore, opts Options, raw string, own []string, startKey string) *stepCache {
	h := opts.fs.holder
	if store == nil || h == nil || startKey == "" || len(own) < 2 || own[0] != raw+".upper" {
		return nil
	}
	return &stepCache{store: store, h: h, raw: raw, upper: own[0], work: raw + ".work", lowers: append([]string{}, own[1:]...), key: startKey, refresh: opts.RefreshStepCache, opts: opts}
}

func (c *stepCache) layers() []string {
	return append([]string{c.upper}, c.lowers...)
}

// finalKey names what the stage built, for a stage or a COPY building on it.
// Empty when part of the stage ran outside the cache.
func (c *stepCache) finalKey() string {
	if c == nil || c.off {
		return ""
	}
	return c.layerKey(c.key)
}

func (c *stepCache) layerKey(key string) string {
	sum := sha256.Sum256([]byte(key + "\x00" + c.below))
	return hex.EncodeToString(sum[:])
}

func (c *stepCache) disable(why string) {
	if c == nil || c.off {
		return
	}
	c.off = true
	c.opts.progressf("  step cache off for the rest of the stage: %s", why)
}

// advance moves the key past in and returns it. Every instruction counts, as
// WORKDIR creates directories and ENV, ARG and USER change what a RUN does.
func (c *stepCache) advance(st stepState, in parse.Instruction, sources string) string {
	if c == nil || c.off {
		return ""
	}
	st.Parent = c.key
	c.key = stepKey(st, in, sources)
	return c.key
}

func (c *stepCache) freshUpper(ctx context.Context) error {
	c.uppers++
	c.upper = fmt.Sprintf("%s.upper%d", c.raw, c.uppers)
	c.work = fmt.Sprintf("%s.work%d", c.raw, c.uppers)
	return c.h.mountOverlay(ctx, c.lowers, c.upper, c.work, c.raw)
}

func (c *stepCache) stack(ctx context.Context, key string) error {
	c.lowers = append([]string{c.store.layer(key)}, c.lowers...)
	return c.freshUpper(ctx)
}

// unit runs one unit of work under key, or stacks the layer a previous build
// kept for it.
func (c *stepCache) unit(ctx context.Context, key, label string, work func() error) error {
	run := func() error {
		if c != nil {
			c.store.ran = true
		}
		return work()
	}
	if c == nil || c.off || key == "" {
		return run()
	}
	if !c.roomForLayer() {
		c.disable("too many layers stacked")
		return run()
	}
	key = c.layerKey(key)
	held, id, err := c.store.hold(key)
	if err != nil {
		c.disable(err.Error())
		return run()
	}
	if id != "" && !c.refresh {
		if err := c.h.run(ctx, "umount", c.raw); err != nil {
			return fmt.Errorf("step cache: %w", err)
		}
		if err := c.stack(ctx, key); err != nil {
			return fmt.Errorf("step cache: stack %s: %w", key, err)
		}
		c.below = id
		c.opts.progressf("  CACHED %s", label)
		return nil
	}
	if err := run(); err != nil {
		return err
	}
	return c.keep(ctx, key, held)
}

func (c *stepCache) keep(ctx context.Context, key string, held *os.File) error {
	if err := c.h.run(ctx, "umount", c.raw); err != nil {
		return fmt.Errorf("step cache: %w", err)
	}
	if err := syncLayer(c.upper); err != nil {
		return fmt.Errorf("step cache: sync %s: %w", c.upper, err)
	}
	id := newLayerID()
	if !c.store.claim(key, held, id, c.refresh) {
		return c.keepOutOfTheStore(ctx, "another build keeps or uses this step")
	}
	size := "0"
	if out, err := c.h.command(ctx, "du", "-sb", c.upper).Output(); err == nil {
		size, _, _ = strings.Cut(string(out), "\t")
	}
	err := os.WriteFile(c.store.layer(key)+".size", []byte(size+"\n"), 0o644)
	if err == nil {
		err = os.Rename(c.upper, c.store.layer(key))
	}
	if err != nil {
		c.store.unclaim(key)
		return c.keepOutOfTheStore(ctx, err.Error())
	}
	c.below = id
	return c.stack(ctx, key)
}

// keepOutOfTheStore goes on with what the unit wrote left in the stage's own
// upper, where no other build will find it.
func (c *stepCache) keepOutOfTheStore(ctx context.Context, why string) error {
	c.disable(why)
	if err := c.h.mountOverlay(ctx, c.lowers, c.upper, c.work, c.raw); err != nil {
		return fmt.Errorf("step cache: %w", err)
	}
	return nil
}

// copySources is what a COPY or ADD reads, for its key. Not cacheable when the
// content cannot be named without fetching it.
func (c *stepCache) copySources(ctx context.Context, df *parse.Dockerfile, stageRootfs []string, in parse.Instruction) (string, error) {
	spec, err := parse.ParseCopy(in.Args)
	if err != nil {
		return "", err
	}
	if spec.From != "" {
		if j, ok := stageIndexByRef(df, stageRootfs, spec.From); ok {
			if c.opts.stageKeys[j] == "" {
				return "", fmt.Errorf("stage %q was not built from the cache", spec.From)
			}
			return "stage:" + c.opts.stageKeys[j], nil
		}
		if namesStage(df, spec.From) {
			return "", fmt.Errorf("stage %q not built", spec.From)
		}
		rootfs, _, err := space.PrepareImageWithConfigFor(ctx, c.opts.cacheRoot, spec.From, c.opts.Platform.Arch)
		if err != nil {
			return "", err
		}
		return "image:" + filepath.Base(rootfs), nil
	}
	var local []string
	for _, s := range spec.Srcs {
		if _, heredoc := parse.HeredocSource(s); heredoc {
			continue
		}
		if in.Op == parse.OpAdd && isRemote(s) {
			if spec.Checksum == "" {
				return "", errors.New("ADD of a URL without --checksum")
			}
			continue
		}
		local = append(local, s)
	}
	if len(local) == 0 {
		return "context:none", nil
	}
	digest, err := contextSourcesDigest(c.opts.ContextDir, local, c.opts.ignorer)
	if err != nil {
		return "", err
	}
	return "context:" + digest, nil
}

var globLiteral = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// bindSources is what the bind mounts of a RUN show it, for its key.
func (c *stepCache) bindSources(ctx context.Context, df *parse.Dockerfile, stageRootfs []string, binds []parse.BindMount) (string, error) {
	var parts []string
	for _, b := range binds {
		var from string
		switch j, ok := stageIndexByRef(df, stageRootfs, b.From); {
		case b.From == "":
			src := strings.TrimPrefix(filepath.Clean("/"+b.Source), "/")
			if src == "" {
				src = "."
			}
			digest, err := contextSourcesDigest(c.opts.ContextDir, []string{globLiteral.Replace(src)}, nil)
			if err != nil {
				return "", err
			}
			from = "context:" + digest
		case ok:
			if c.opts.stageKeys[j] == "" {
				return "", fmt.Errorf("stage %q was not built from the cache", b.From)
			}
			from = "stage:" + c.opts.stageKeys[j]
		case namesStage(df, b.From):
			return "", fmt.Errorf("stage %q not built", b.From)
		default:
			rootfs, _, err := space.PrepareImageWithConfigFor(ctx, c.opts.cacheRoot, b.From, c.opts.Platform.Arch)
			if err != nil {
				return "", err
			}
			from = "image:" + filepath.Base(rootfs)
		}
		parts = append(parts, from+" "+b.Source+" "+b.Target)
	}
	return strings.Join(parts, "\n"), nil
}
