// Command gen downloads the pinned OCI helper binaries (runc, slirp4netns)
// into the embed package's bin/ dir and verifies each against its pinned
// sha256. Invoked by `go generate ./space/embed/`.
//
// With -sources <file> it writes the source archives of those helpers to one
// tar instead, which has to be published next to every binary embedding them.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/lalternativefabrique/sklp/space/embed/meta"
	"github.com/lalternativefabrique/sklp/space/embed/pinned"
	"github.com/lalternativefabrique/sklp/space/embed/sources"
)

func main() {
	out := flag.String("sources", "", "write the helpers' source archives to this tar file")
	flag.Parse()
	run := fetchHelpers
	if *out != "" {
		run = func(dir string) error { return writeSources(dir, *out) }
	}
	if err := generate(run); err != nil {
		fmt.Fprintf(os.Stderr, "embed/gen: %v\n", err)
		os.Exit(1)
	}
}

func generate(run func(embedDir string) error) error {
	_, self, _, ok := runtime.Caller(0)
	if !ok {
		return fmt.Errorf("cannot resolve caller path")
	}
	return run(filepath.Dir(filepath.Dir(self)))
}

func fetchHelpers(embedDir string) error {
	dst := filepath.Join(embedDir, "bin")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, a := range meta.Assets {
		fetched, err := pinned.Ensure(filepath.Join(dst, a.Name), a.URL, a.SHA256, 0o755)
		if err != nil {
			return fmt.Errorf("%s: %w", a.Name, err)
		}
		if fetched {
			fmt.Printf("embed/gen: fetched %s from %s (sha256 ok)\n", a.Name, a.URL)
		} else {
			fmt.Printf("embed/gen: %s up to date\n", a.Name)
		}
	}
	return nil
}

func writeSources(embedDir, out string) error {
	dir, err := sources.Fetch(embedDir)
	if err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	if err := sources.WriteTar(f, dir, meta.Sources); err != nil {
		f.Close()
		os.Remove(out)
		return err
	}
	fmt.Printf("embed/gen: wrote %s\n", out)
	return f.Close()
}
