package imagebuild

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CopySpec is a parsed COPY instruction. From is the source stage name/index
// for `COPY --from=<stage>` (empty = copy from the host build context). Srcs are
// the source paths (relative to the context or the from-stage rootfs); Dst is
// the destination path in the current stage's rootfs.
type CopySpec struct {
	From  string // stage ref for --from=, "" = host build context
	Chown string // --chown=uid:gid (optional; "" = preserve)
	Chmod string // --chmod=<octal> (optional; "" = preserve)
	// Checksum is ADD's --checksum=sha256:<hex> for a URL source.
	Checksum string
	Srcs     []string // one or more source paths
	Dst      string   // destination path
}

// parseCopy parses `COPY [--from=X] [--chown=U:G] src... dst`. Docker allows
// multiple sources with the last token as the destination. Flags may appear in
// any order before the paths.
func ParseCopy(args string) (CopySpec, error) {
	var c CopySpec
	fields := strings.Fields(args)
	var paths []string
	for _, f := range fields {
		switch {
		case strings.HasPrefix(f, "--from="):
			c.From = strings.TrimPrefix(f, "--from=")
		case strings.HasPrefix(f, "--chown="):
			c.Chown = strings.TrimPrefix(f, "--chown=")
		case strings.HasPrefix(f, "--chmod="):
			c.Chmod = strings.TrimPrefix(f, "--chmod=")
			if _, err := strconv.ParseUint(c.Chmod, 8, 32); err != nil {
				return CopySpec{}, fmt.Errorf("COPY --chmod=%q: only octal modes are supported", c.Chmod)
			}
		case strings.HasPrefix(f, "--checksum="):
			c.Checksum = strings.TrimPrefix(f, "--checksum=")
		case f == "--link" || strings.HasPrefix(f, "--link="):
		case strings.HasPrefix(f, "--"):
			return CopySpec{}, fmt.Errorf("COPY: unsupported flag %q", f)
		default:
			paths = append(paths, f)
		}
	}
	if len(paths) < 2 {
		return CopySpec{}, fmt.Errorf("COPY needs at least one source and a destination, got %q", args)
	}
	c.Srcs = paths[:len(paths)-1]
	c.Dst = paths[len(paths)-1]
	return c, nil
}

// RunSpec is a parsed RUN instruction: the shell command plus any
// `--mount=type=secret,id=…[,env=…|target=…]` mounts it requested. Only the
// secret mount type is supported (the one real Dockerfiles use for private
// fetches); other mount types are rejected.
type RunSpec struct {
	Cmd     string
	Secrets []SecretMount
	Caches  []CacheMount
	Binds   []BindMount
}

// BindMount is a RUN --mount=type=bind request: Source, read from the build
// context or from the stage or image named by From, appears at Target for the
// RUN only. Writes are kept from the source and dropped after the RUN.
type BindMount struct {
	Source    string
	Target    string
	From      string
	ReadWrite bool
}

// CacheMount is a RUN --mount=type=cache request: a dir kept across builds and
// never part of the image. ID names the cache, the target when unset. UID, GID
// and Mode own the cache dir, root and 0755 unless the mount sets them.
type CacheMount struct {
	ID     string
	Target string
	UID    int
	GID    int
	Mode   uint32
}

// SecretMount is a RUN --mount=type=secret request. ID is the secret name the
// build was given; Target is where it appears inside the RUN (default
// /run/secrets/<id>).
type SecretMount struct {
	ID     string
	Target string
}

// parseRun parses a RUN body, peeling any leading `--mount=...` flags. The
// remainder is the shell command. Docker's --mount uses comma-separated
// key=value inside one token.
func ParseRun(args string) (RunSpec, error) {
	var r RunSpec
	rest := strings.TrimSpace(args)
	for strings.HasPrefix(rest, "--mount=") {
		// Take up to the next whitespace as the mount token.
		tok := rest
		if sp := strings.IndexAny(rest, " \t"); sp >= 0 {
			tok = rest[:sp]
			rest = strings.TrimSpace(rest[sp:])
		} else {
			rest = ""
		}
		m, err := parseMount(strings.TrimPrefix(tok, "--mount="))
		if err != nil {
			return RunSpec{}, err
		}
		switch m := m.(type) {
		case CacheMount:
			r.Caches = append(r.Caches, m)
		case BindMount:
			r.Binds = append(r.Binds, m)
		case SecretMount:
			r.Secrets = append(r.Secrets, m)
		}
	}
	r.Cmd = rest
	return r, nil
}

func parseMount(spec string) (any, error) {
	var m SecretMount
	var typ, source, from string
	rw := false
	cache := CacheMount{Mode: 0o755}
	for _, kv := range strings.Split(spec, ",") {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "type":
			typ = v
		case "id":
			m.ID = v
		case "target", "dst", "destination":
			m.Target = v
		case "source", "src":
			source = v
		case "from":
			from = v
		case "rw", "readwrite":
			rw = v == "" || v == "true"
		case "ro", "readonly":
			rw = v == "false"
		case "uid", "gid":
			n, err := strconv.ParseUint(v, 10, 31)
			if err != nil {
				return nil, fmt.Errorf("RUN --mount %s=%q: not a number", k, v)
			}
			if k == "uid" {
				cache.UID = int(n)
			} else {
				cache.GID = int(n)
			}
		case "mode":
			n, err := strconv.ParseUint(v, 8, 32)
			if err != nil || n > 0o7777 {
				return nil, fmt.Errorf("RUN --mount mode=%q: not an octal file mode", v)
			}
			cache.Mode = uint32(n)
		case "required", "sharing", "env":
		}
	}
	switch typ {
	case "cache":
		if m.Target == "" {
			return nil, fmt.Errorf("RUN --mount=type=cache needs a target")
		}
		cache.ID, cache.Target = m.ID, m.Target
		if cache.ID == "" {
			cache.ID = m.Target
		}
		return cache, nil
	case "", "bind":
		if m.Target == "" {
			return nil, fmt.Errorf("RUN --mount=type=bind needs a target")
		}
		if source == "" {
			source = "."
		}
		return BindMount{Source: source, Target: m.Target, From: from, ReadWrite: rw}, nil
	case "secret":
	default:
		return nil, fmt.Errorf("RUN --mount type %q not supported (only bind, cache and secret)", typ)
	}
	if m.ID == "" {
		return nil, fmt.Errorf("RUN --mount=type=secret needs an id")
	}
	if m.Target == "" {
		m.Target = "/run/secrets/" + m.ID
	}
	return m, nil
}

// DefaultShell is the shell a shell-form instruction runs under until a SHELL
// instruction replaces it.
var DefaultShell = []string{"/bin/sh", "-c"}

// ExecForm returns the argv of a JSON exec-form value (["a","b"]).
func ExecForm(args string) ([]string, bool) {
	s := strings.TrimSpace(args)
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	var argv []string
	if err := json.Unmarshal([]byte(s), &argv); err != nil {
		return nil, false
	}
	return argv, true
}

// ParseShell parses a SHELL instruction, which Docker accepts in exec form only.
func ParseShell(args string) ([]string, error) {
	argv, ok := ExecForm(args)
	if !ok || len(argv) == 0 {
		return nil, fmt.Errorf(`SHELL needs a JSON array, e.g. SHELL ["/bin/bash", "-c"]`)
	}
	return argv, nil
}

// ParseVolume parses a VOLUME instruction: a JSON array or space-separated paths.
func ParseVolume(args string) []string {
	if argv, ok := ExecForm(args); ok {
		return argv
	}
	return strings.Fields(args)
}

// ParseExec parses an ENTRYPOINT/CMD value under the default shell.
func ParseExec(args string) []string { return ParseExecShell(args, nil) }

// ParseExecShell parses an ENTRYPOINT/CMD value: the JSON exec form is the
// argv, the shell form runs under shell (DefaultShell when nil).
func ParseExecShell(args string, shell []string) []string {
	if argv, ok := ExecForm(args); ok {
		return argv
	}
	if len(shell) == 0 {
		shell = DefaultShell
	}
	return append(append([]string{}, shell...), strings.TrimSpace(args))
}

// EnvVar is one parsed KEY=value pair from an ENV (or LABEL) instruction.
type EnvVar struct{ Key, Value string }

// ParseEnv parses an ENV instruction's args into ordered KEY=value pairs,
// supporting both Docker forms:
//
//	ENV KEY=val KEY2="v 2" KEY3=val3   (multi-pair; values may be quoted)
//	ENV KEY rest of the line is value  (legacy single-pair, no '=')
//
// The legacy form is detected when the first whitespace-separated token has no
// '='; then everything after the key is a single value. The multi-pair form
// splits on whitespace between tokens, honouring double/single quotes around a
// value so `K="a b"` keeps the space. Surrounding quotes are stripped.
func ParseEnv(args string) []EnvVar {
	s := strings.TrimSpace(args)
	if s == "" {
		return nil
	}
	// Legacy `ENV KEY value...` form: first token has no '='.
	first := strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(first) > 0 && !strings.Contains(first[0], "=") {
		k := first[0]
		v := strings.TrimSpace(strings.TrimPrefix(s, k))
		return []EnvVar{{Key: k, Value: trimQuotes(v)}}
	}

	var out []EnvVar
	var key, val strings.Builder
	inKey := true
	var quote rune // active quote char, 0 = none
	flush := func() {
		if key.Len() > 0 {
			out = append(out, EnvVar{Key: key.String(), Value: trimQuotes(val.String())})
		}
		key.Reset()
		val.Reset()
		inKey = true
	}
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				val.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			inKey = false
		case (r == ' ' || r == '\t') && !inKey:
			flush()
		case (r == ' ' || r == '\t') && inKey:
			// whitespace before any '=' (between pairs) — skip.
		case r == '=' && inKey:
			inKey = false
		case inKey:
			key.WriteRune(r)
		default:
			val.WriteRune(r)
		}
	}
	flush()
	return out
}

// trimQuotes strips one layer of matching surrounding double or single quotes.
func trimQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// Healthcheck is a parsed HEALTHCHECK, in the shape Docker stores in the image
// config. Test is ["NONE"] to disable an inherited check.
type Healthcheck struct {
	Test          []string      `json:"Test"`
	Interval      time.Duration `json:"Interval,omitempty"`
	Timeout       time.Duration `json:"Timeout,omitempty"`
	StartPeriod   time.Duration `json:"StartPeriod,omitempty"`
	StartInterval time.Duration `json:"StartInterval,omitempty"`
	Retries       int           `json:"Retries,omitempty"`
}

func ParseHealthcheck(args string) (*Healthcheck, error) {
	rest := strings.TrimSpace(args)
	if strings.EqualFold(rest, "NONE") {
		return &Healthcheck{Test: []string{"NONE"}}, nil
	}
	h := &Healthcheck{}
	for strings.HasPrefix(rest, "--") {
		tok, after, _ := strings.Cut(rest, " ")
		rest = strings.TrimSpace(after)
		k, v, ok := strings.Cut(strings.TrimPrefix(tok, "--"), "=")
		if !ok {
			return nil, fmt.Errorf("HEALTHCHECK: flag %q needs a value", tok)
		}
		var err error
		switch k {
		case "interval":
			h.Interval, err = time.ParseDuration(v)
		case "timeout":
			h.Timeout, err = time.ParseDuration(v)
		case "start-period":
			h.StartPeriod, err = time.ParseDuration(v)
		case "start-interval":
			h.StartInterval, err = time.ParseDuration(v)
		case "retries":
			h.Retries, err = strconv.Atoi(v)
		default:
			return nil, fmt.Errorf("HEALTHCHECK: unsupported flag %q", tok)
		}
		if err != nil {
			return nil, fmt.Errorf("HEALTHCHECK %s: %w", tok, err)
		}
	}
	kw, cmd, _ := strings.Cut(rest, " ")
	if !strings.EqualFold(kw, "CMD") || strings.TrimSpace(cmd) == "" {
		return nil, fmt.Errorf("HEALTHCHECK must be NONE or [flags] CMD <command>")
	}
	cmd = strings.TrimSpace(cmd)
	var argv []string
	if strings.HasPrefix(cmd, "[") && json.Unmarshal([]byte(cmd), &argv) == nil {
		h.Test = append([]string{"CMD"}, argv...)
	} else {
		h.Test = []string{"CMD-SHELL", cmd}
	}
	return h, nil
}
