// Command gen writes THIRD_PARTY_NOTICES. Run it with `go generate .` after
// changing a dependency or an embedded helper.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/lalternativefabrique/sklp/internal/notices"
	"github.com/lalternativefabrique/sklp/space/embed/pinned"
	"github.com/lalternativefabrique/sklp/space/embed/sources"
)

const (
	goLicenseURL    = "https://raw.githubusercontent.com/golang/go/go1.26.12/LICENSE"
	goLicenseSHA256 = "911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad"
)

func main() {
	if err := run("."); err != nil {
		fmt.Fprintln(os.Stderr, "notices/gen:", err)
		os.Exit(1)
	}
}

func run(repo string) error {
	archives, err := sources.Fetch(filepath.Join(repo, "space", "embed"))
	if err != nil {
		return err
	}
	goLicense := filepath.Join(archives, "go-LICENSE")
	if _, err := pinned.Ensure(goLicense, goLicenseURL, goLicenseSHA256, 0o644); err != nil {
		return err
	}
	goText, err := os.ReadFile(goLicense)
	if err != nil {
		return err
	}
	modules, err := notices.Modules(repo)
	if err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(repo, "THIRD_PARTY_NOTICES"))
	if err != nil {
		return err
	}
	if err := notices.Write(f, archives, string(goText), modules); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
