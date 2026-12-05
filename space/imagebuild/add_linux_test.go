//go:build linux

package imagebuild

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	parse "github.com/lalternativefabrique/sklp/pipeline/imagebuild"
)

func TestRunCommand(t *testing.T) {
	bash := []string{"/bin/bash", "-c"}
	doc := []parse.Heredoc{{Name: "EOF", Body: "echo a\n"}}
	for _, c := range []struct {
		name  string
		cmd   string
		docs  []parse.Heredoc
		shell []string
		want  string
	}{
		{"shell form under the default shell", "echo hi", nil, nil, "echo hi"},
		{"shell form under SHELL", "echo hi", nil, bash, `'/bin/bash' '-c' 'echo hi'`},
		{"exec form ignores SHELL", `["echo", "it's"]`, nil, bash, `'echo' 'it'\''s'`},
		{"heredoc-only runs the body", "<<EOF", doc, nil, "'/bin/sh' '-c' 'echo a\n'"},
		{"heredoc in a command stays a shell heredoc", "cat <<EOF > /f", doc, nil, "cat <<EOF > /f\necho a\nEOF"},
		{"heredoc in a command under SHELL", "cat <<EOF", doc, bash, "'/bin/bash' '-c' 'cat <<EOF\necho a\nEOF'"},
	} {
		if got := runCommand(c.cmd, c.docs, c.shell); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIsTarArchive(t *testing.T) {
	dir := t.TempDir()
	writeTarGz(t, filepath.Join(dir, "a.tgz"))
	f, err := os.Create(filepath.Join(dir, "plain.gz"))
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	gz.Write([]byte("not a tar"))
	gz.Close()
	f.Close()
	os.WriteFile(filepath.Join(dir, "text"), []byte("hello"), 0o644)
	for name, want := range map[string]bool{"a.tgz": true, "plain.gz": false, "text": false} {
		if got := isTarArchive(filepath.Join(dir, name)); got != want {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	if isTarArchive(dir) {
		t.Error("a directory is not an archive")
	}
}
