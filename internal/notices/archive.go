package notices

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ulikunitz/xz"

	"github.com/lalternativefabrique/sklp/space/embed/meta"
)

// archiveTexts reads the license texts of a source archive. An entry of
// s.Licenses ending in "/" stands for every license file below it.
func archiveTexts(dir string, s meta.Source) ([]string, error) {
	f, err := os.Open(filepath.Join(dir, s.Name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, err := decompress(s.Name, f)
	if err != nil {
		return nil, err
	}

	found := map[string][]string{}
	for tr := tar.NewReader(r); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		_, name, _ := strings.Cut(h.Name, "/")
		want := matching(s.Licenses, name)
		if want == "" || h.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		found[want] = append(found[want], string(body))
	}

	var texts []string
	for _, want := range s.Licenses {
		if len(found[want]) == 0 {
			return nil, fmt.Errorf("no license text at %s", want)
		}
		texts = append(texts, found[want]...)
	}
	return texts, nil
}

func matching(wanted []string, name string) string {
	if slices.Contains(wanted, name) {
		return name
	}
	for _, w := range wanted {
		if strings.HasSuffix(w, "/") && strings.HasPrefix(name, w) && licenseFile.MatchString(path.Base(name)) {
			return w
		}
	}
	return ""
}

func decompress(name string, r io.Reader) (io.Reader, error) {
	if strings.HasSuffix(name, ".xz") {
		return xz.NewReader(r)
	}
	return gzip.NewReader(r)
}
