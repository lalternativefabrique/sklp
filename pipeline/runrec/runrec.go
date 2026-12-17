// Package runrec keeps a record of every pipeline running on this host, so a
// publish or a release, which runs no space, is as visible as a CI or a dev
// stack.
package runrec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"
)

type Record struct {
	ID      string    `json:"id"`
	PID     int       `json:"pid"`
	Repo    string    `json:"repo"`
	Task    string    `json:"task"`
	Started time.Time `json:"started"`
	Step    string    `json:"step,omitempty"`
	Log     string    `json:"log,omitempty"`
}

type Run struct {
	mu   sync.Mutex
	path string
	rec  Record
}

func Dir() string {
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return filepath.Join(os.TempDir(), "sklp-runs")
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "sklp", "runs")
}

// Start records a running pipeline. A nil Run is valid and records nothing,
// so a failure here never fails the pipeline.
func Start(repo, task, logPath string) *Run {
	now := time.Now()
	pid := os.Getpid()
	rec := Record{
		ID:      now.UTC().Format("20060102-150405") + "-" + strconv.Itoa(pid),
		PID:     pid,
		Repo:    repo,
		Task:    task,
		Started: now,
		Log:     logPath,
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return nil
	}
	r := &Run{path: filepath.Join(Dir(), rec.ID+".json"), rec: rec}
	if r.write() != nil {
		return nil
	}
	return r
}

func (r *Run) Step(name string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rec.Step = name
	_ = r.write()
}

func (r *Run) Done() {
	if r == nil {
		return
	}
	_ = os.Remove(r.path)
}

func (r *Run) write() error {
	blob, err := json.Marshal(r.rec)
	if err != nil {
		return err
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, blob, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, r.path)
}

// List returns the pipelines still running, oldest first, and drops the
// records of runs whose process is gone.
func List() []Record {
	entries, err := os.ReadDir(Dir())
	if err != nil {
		return nil
	}
	var out []Record
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(Dir(), e.Name())
		blob, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var rec Record
		if json.Unmarshal(blob, &rec) != nil || !alive(rec.PID) {
			_ = os.Remove(path)
			continue
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started.Before(out[j].Started) })
	return out
}

func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
