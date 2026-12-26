// Package notices assembles THIRD_PARTY_NOTICES from what the released
// binaries actually contain.
package notices

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type platform struct{ os, arch, cgo string }

// released mirrors the build matrix of scripts/build-cli-binaries.sh.
var released = map[platform][]string{
	{"linux", "amd64", "0"}:  {"./cmd/sklp", "./cmd/sklet", "./cmd/sklp-relay-bridge"},
	{"linux", "arm64", "0"}:  {"./cmd/sklp", "./cmd/sklet", "./cmd/sklp-relay-bridge"},
	{"darwin", "arm64", "1"}: {"./cmd/sklp"},
	{"darwin", "amd64", "0"}: {"./cmd/sklp"},
}

// Module is a Go module linked into at least one released binary.
type Module struct {
	Path, Version string
	Dir           string
	licenses      map[string]bool
}

func (m Module) String() string { return m.Path + " " + m.Version }

type listedPackage struct {
	Dir    string
	Module *struct {
		Path, Version, Dir string
		Main               bool
	}
}

// Modules lists the modules linked into the released binaries, sorted by path.
func Modules(repo string) ([]Module, error) {
	byPath := map[string]Module{}
	for p, pkgs := range released {
		listed, err := listPackages(repo, p, pkgs)
		if err != nil {
			return nil, err
		}
		for _, pkg := range listed {
			if pkg.Module == nil || pkg.Module.Main {
				continue
			}
			m, ok := byPath[pkg.Module.Path]
			if !ok {
				m = Module{Path: pkg.Module.Path, Version: pkg.Module.Version, Dir: pkg.Module.Dir, licenses: map[string]bool{}}
				byPath[m.Path] = m
			}
			if err := m.collectLicenses(pkg.Dir); err != nil {
				return nil, err
			}
		}
	}
	modules := make([]Module, 0, len(byPath))
	for _, m := range byPath {
		modules = append(modules, m)
	}
	slices.SortFunc(modules, func(a, b Module) int { return strings.Compare(a.Path, b.Path) })
	return modules, nil
}

func listPackages(repo string, p platform, pkgs []string) ([]listedPackage, error) {
	cmd := exec.Command("go", append([]string{"list", "-deps", "-json=Dir,Module"}, pkgs...)...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GOOS="+p.os, "GOARCH="+p.arch, "CGO_ENABLED="+p.cgo)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list for %s/%s: %w\n%s", p.os, p.arch, err, stderr.String())
	}
	var listed []listedPackage
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var pkg listedPackage
		if err := dec.Decode(&pkg); errors.Is(err, io.EOF) {
			return listed, nil
		} else if err != nil {
			return nil, err
		}
		listed = append(listed, pkg)
	}
}

var licenseFile = regexp.MustCompile(`(?i)^(licen[sc]e|copying|notice|copyright|patents)([.-](txt|md|bsd|mpl-2\.0))?$`)

// collectLicenses records the license files between a linked package and its
// module root: some modules carry code under a second license in a
// subdirectory.
func (m Module) collectLicenses(dir string) error {
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if !e.IsDir() && licenseFile.MatchString(e.Name()) {
				rel, err := filepath.Rel(m.Dir, filepath.Join(dir, e.Name()))
				if err != nil {
					return err
				}
				m.licenses[rel] = true
			}
		}
		if dir == m.Dir {
			return nil
		}
		dir = filepath.Dir(dir)
	}
}

func (m Module) texts() ([]string, error) {
	files := make([]string, 0, len(m.licenses))
	for f := range m.licenses {
		files = append(files, f)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s has no license file", m)
	}
	slices.Sort(files)
	var texts []string
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(m.Dir, f))
		if err != nil {
			return nil, err
		}
		texts = append(texts, string(b))
	}
	return texts, nil
}
