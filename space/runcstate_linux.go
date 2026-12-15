package space

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type runcState struct {
	dir     string
	pid     int
	start   string
	bundle  string
	cgroups map[string]string
}

// readRuncState loads <runcRoot>/<id>/state.json, the file `runc state` and
// `runc list` read, so listing spaces does not exec runc once per container.
func readRuncState(runcRoot, id string) (runcState, bool) {
	if id == "" || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return runcState{}, false
	}
	dir := filepath.Join(runcRoot, id)
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return runcState{}, false
	}
	var st struct {
		Pid         int               `json:"init_process_pid"`
		Start       json.Number       `json:"init_process_start"`
		CgroupPaths map[string]string `json:"cgroup_paths"`
		Config      struct {
			Labels []string `json:"labels"`
		} `json:"config"`
	}
	if json.Unmarshal(raw, &st) != nil {
		return runcState{}, false
	}
	s := runcState{dir: dir, pid: st.Pid, start: st.Start.String(), cgroups: st.CgroupPaths}
	for _, l := range st.Config.Labels {
		if v, ok := strings.CutPrefix(l, "bundle="); ok {
			s.bundle = v
		}
	}
	return s, true
}

// listRuncStates mirrors `runc list -q`. ok is false when the root cannot be
// read, so the caller falls back to runc itself.
func listRuncStates(runcRoot string) (ids []string, ok bool) {
	entries, err := os.ReadDir(runcRoot)
	if err != nil {
		return nil, false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(runcRoot, e.Name(), "state.json")); err == nil {
			ids = append(ids, e.Name())
		}
	}
	return ids, true
}

// status follows runc's own rule: an init that is gone, a zombie, or a reused
// pid whose start time differs means stopped; a pending exec.fifo means created.
func (s runcState) status() string {
	if !s.initAlive() {
		return "stopped"
	}
	if _, err := os.Stat(filepath.Join(s.dir, "exec.fifo")); err == nil {
		return "created"
	}
	if s.frozen() {
		return "paused"
	}
	return "running"
}

func (s runcState) initAlive() bool {
	if s.pid <= 0 {
		return false
	}
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(s.pid) + "/stat")
	if err != nil {
		return false
	}
	i := strings.LastIndexByte(string(raw), ')')
	if i < 0 {
		return false
	}
	f := strings.Fields(string(raw)[i+1:])
	if len(f) < 20 {
		return false
	}
	if f[0] == "Z" || f[0] == "X" {
		return false
	}
	return f[19] == s.start
}

func (s runcState) frozen() bool {
	if p := s.cgroups[""]; p != "" {
		b, err := os.ReadFile(filepath.Join(p, "cgroup.freeze"))
		return err == nil && strings.TrimSpace(string(b)) == "1"
	}
	if p := s.cgroups["freezer"]; p != "" {
		b, err := os.ReadFile(filepath.Join(p, "freezer.state"))
		return err == nil && strings.TrimSpace(string(b)) == "FROZEN"
	}
	return false
}
