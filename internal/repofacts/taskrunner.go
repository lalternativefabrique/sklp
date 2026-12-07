package repofacts

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type TaskRunnerFacts struct {
	Tool     string            `json:"tool"`
	Path     string            `json:"path"`
	Targets  []string          `json:"targets,omitempty"`
	Commands map[string]string `json:"commands,omitempty"`
}

var ciTargetOrder = []string{"lint", "check", "typecheck", "vet", "test"}

var devTargetOrder = []string{"dev", "serve", "start", "run"}

func detectTaskRunners(root, nodePM string) []TaskRunnerFacts {
	var out []TaskRunnerFacts
	add := func(tool, path string, targets []string) {
		if len(targets) > 0 {
			out = append(out, TaskRunnerFacts{Tool: tool, Path: path, Targets: targets})
		}
	}
	if mk := detectMakefile(root); mk != nil {
		add("make", mk.Path, mk.Targets)
	}
	for _, name := range []string{"justfile", "Justfile", ".justfile"} {
		if p := filepath.Join(root, name); isFile(p) {
			add("just", name, parseJustRecipes(p))
			break
		}
	}
	for _, name := range []string{"Taskfile.yml", "Taskfile.yaml", "taskfile.yml", "taskfile.yaml"} {
		if p := filepath.Join(root, name); isFile(p) {
			add("task", name, parseTaskfileTasks(p))
			break
		}
	}
	for _, name := range []string{"mise.toml", ".mise.toml"} {
		if p := filepath.Join(root, name); isFile(p) {
			targets, commands := parseMiseTasks(p)
			if len(targets) > 0 {
				out = append(out, TaskRunnerFacts{Tool: "mise", Path: name, Targets: targets, Commands: commands})
			}
			break
		}
	}
	if isFile(filepath.Join(root, "turbo.json")) {
		add(nodeRunnerTool("turbo", nodePM), "turbo.json", parseJSONKeys(filepath.Join(root, "turbo.json"), "tasks", "pipeline"))
	}
	if isFile(filepath.Join(root, "nx.json")) {
		add(nodeRunnerTool("nx", nodePM), "nx.json", parseJSONKeys(filepath.Join(root, "nx.json"), "targetDefaults"))
	}
	for _, name := range []string{"deno.json", "deno.jsonc"} {
		if p := filepath.Join(root, name); isFile(p) {
			add("deno", name, parseJSONKeys(p, "tasks"))
			break
		}
	}
	return out
}

func nodeRunnerTool(runner, pm string) string {
	if pm == "" {
		pm = "npm"
	}
	return runner + ":" + pm
}

func (r TaskRunnerFacts) Command(target string) string {
	tool, pm, _ := strings.Cut(r.Tool, ":")
	switch tool {
	case "make":
		return "make " + target
	case "just":
		return "just " + target
	case "task":
		return "task " + target
	case "mise":
		if cmd := r.Commands[target]; cmd != "" {
			return cmd
		}
		return "mise run " + target
	case "deno":
		return "deno task " + target
	case "turbo":
		return nodeExec(pm) + " turbo run " + target
	case "nx":
		return nodeExec(pm) + " nx run-many -t " + target
	}
	return ""
}

func (r TaskRunnerFacts) Tools() []string {
	tool, pm, _ := strings.Cut(r.Tool, ":")
	switch tool {
	case "just", "task":
		return nil
	case "deno":
		return []string{"deno"}
	case "turbo", "nx":
		if pm == "pnpm" || pm == "yarn" || pm == "bun" {
			return []string{"node", pm}
		}
		return []string{"node"}
	}
	return nil
}

func (r TaskRunnerFacts) Has(target string) bool {
	for _, t := range r.Targets {
		if t == target {
			return true
		}
	}
	return false
}

func nodeExec(pm string) string {
	switch pm {
	case "pnpm":
		return "pnpm exec"
	case "yarn":
		return "yarn"
	case "bun":
		return "bunx"
	}
	return "npx"
}

func pickRunner(runners []TaskRunnerFacts, wanted []string) (TaskRunnerFacts, []string) {
	for _, r := range runners {
		var hits []string
		for _, t := range wanted {
			if r.Has(t) {
				hits = append(hits, t)
			}
		}
		if len(hits) > 0 {
			return r, hits
		}
	}
	return TaskRunnerFacts{}, nil
}

var justNameRe = regexp.MustCompile(`^@?([A-Za-z0-9][A-Za-z0-9_-]*)`)

func justRecipeName(line string) string {
	m := justNameRe.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	rest := strings.TrimLeft(line[len(m[0]):], " ")
	if strings.HasPrefix(rest, ":=") {
		return ""
	}
	var quote rune
	for i, c := range rest {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == ':':
			if !strings.HasPrefix(rest[i:], ":=") {
				return m[1]
			}
			return ""
		}
	}
	return ""
}

func parseJustRecipes(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' || line[0] == '[' {
			continue
		}
		first := strings.Fields(line)[0]
		switch first {
		case "set", "alias", "export", "import", "mod":
			continue
		}
		name := justRecipeName(line)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func parseTaskfileTasks(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Tasks yaml.Node `yaml:"tasks"`
	}
	if yaml.Unmarshal(raw, &doc) != nil || doc.Tasks.Kind != yaml.MappingNode {
		return nil
	}
	var out []string
	for i := 0; i+1 < len(doc.Tasks.Content); i += 2 {
		out = append(out, doc.Tasks.Content[i].Value)
	}
	return out
}

var (
	miseTaskTableRe = regexp.MustCompile(`^\[tasks\.("?)([A-Za-z0-9:_-]+)("?)\]`)
	miseTaskKeyRe   = regexp.MustCompile(`^("?)([A-Za-z0-9:_-]+)("?)\s*=\s*(.*)$`)
	tomlStringRe    = regexp.MustCompile(`^"((?:[^"\\]|\\.)*)"\s*(#.*)?$|^'([^']*)'\s*(#.*)?$`)
)

func tomlString(v string) (string, bool) {
	m := tomlStringRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return "", false
	}
	if m[1] != "" {
		return strings.ReplaceAll(m[1], `\"`, `"`), true
	}
	return m[3], true
}

func parseMiseTasks(path string) ([]string, map[string]string) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	defer f.Close()
	var out []string
	commands := map[string]string{}
	seen := map[string]bool{}
	inTasks, table := false, ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			inTasks, table = line == "[tasks]", ""
			if m := miseTaskTableRe.FindStringSubmatch(line); m != nil {
				table = m[2]
				if !seen[table] {
					seen[table] = true
					out = append(out, table)
				}
			}
			continue
		}
		m := miseTaskKeyRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		switch {
		case inTasks:
			if !seen[m[2]] {
				seen[m[2]] = true
				out = append(out, m[2])
			}
			if cmd, ok := tomlString(m[4]); ok {
				commands[m[2]] = cmd
			}
		case table != "" && m[2] == "run":
			if cmd, ok := tomlString(m[4]); ok {
				commands[table] = cmd
			}
		}
	}
	return out, commands
}

func declaredToolVersions(root string) map[string]string {
	out := map[string]string{}
	alias := map[string]string{"nodejs": "node", "golang": "go"}
	set := func(name, version string) {
		if a, ok := alias[name]; ok {
			name = a
		}
		if version != "" && out[name] == "" {
			out[name] = version
		}
	}
	for _, name := range []string{"mise.toml", ".mise.toml"} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		inTools := false
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") {
				inTools = line == "[tools]"
				continue
			}
			if !inTools {
				continue
			}
			if m := miseTaskKeyRe.FindStringSubmatch(line); m != nil {
				if v, ok := tomlString(m[4]); ok {
					set(m[2], v)
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(root, ".tool-versions")); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			if fields := strings.Fields(line); len(fields) >= 2 && !strings.HasPrefix(fields[0], "#") {
				set(fields[0], fields[1])
			}
		}
	}
	return out
}

func parseJSONKeys(path string, fields ...string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(stripJSONComments(raw), &doc) != nil {
		return nil
	}
	for _, field := range fields {
		var m map[string]json.RawMessage
		if json.Unmarshal(doc[field], &m) != nil || len(m) == 0 {
			continue
		}
		out := make([]string, 0, len(m))
		for k := range m {
			if _, task, ok := strings.Cut(k, "#"); ok {
				k = task
			}
			out = append(out, k)
		}
		sort.Strings(out)
		return dedupeTools(out)
	}
	return nil
}

func stripJSONComments(raw []byte) []byte {
	var b strings.Builder
	inString := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if inString {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(raw) {
				i++
				b.WriteByte(raw[i])
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(raw) && raw[i+1] == '/' {
			for i < len(raw) && raw[i] != '\n' {
				i++
			}
			b.WriteByte('\n')
			continue
		}
		if c == '/' && i+1 < len(raw) && raw[i+1] == '*' {
			i += 2
			for i+1 < len(raw) && !(raw[i] == '*' && raw[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		b.WriteByte(c)
	}
	return []byte(b.String())
}

func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}
