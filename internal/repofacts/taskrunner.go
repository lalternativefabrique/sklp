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
	Tool    string   `json:"tool"`
	Path    string   `json:"path"`
	Targets []string `json:"targets,omitempty"`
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
			add("mise", name, parseMiseTasks(p))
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
	case "deno":
		return []string{"deno"}
	case "turbo", "nx":
		return dedupeTools([]string{"node", pm})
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
	miseTaskKeyRe   = regexp.MustCompile(`^("?)([A-Za-z0-9:_-]+)("?)\s*=`)
)

func parseMiseTasks(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	seen := map[string]bool{}
	inTasks := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			inTasks = line == "[tasks]"
			if m := miseTaskTableRe.FindStringSubmatch(line); m != nil && !seen[m[2]] {
				seen[m[2]] = true
				out = append(out, m[2])
			}
			continue
		}
		if inTasks {
			if m := miseTaskKeyRe.FindStringSubmatch(line); m != nil && !seen[m[2]] {
				seen[m[2]] = true
				out = append(out, m[2])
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
