//go:build linux

package imagebuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func writeTarGz(t *testing.T, p string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range []*tar.Header{
		{Name: "bin/", Typeflag: tar.TypeDir, Mode: 0o755, Uid: 1234, Gid: 1234},
		{Name: "bin/tool", Typeflag: tar.TypeReg, Mode: 0o755, Uid: 1234, Gid: 1234, Size: 5},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			tw.Write([]byte("tool\n"))
		}
	}
	tw.Close()
	gz.Close()
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuild_AddHeredocAndShell(t *testing.T) {
	cache := instructionsCache(t)
	ctxDir := t.TempDir()
	writeTarGz(t, filepath.Join(ctxDir, "app.tar.gz"))
	var notTar bytes.Buffer
	gz := gzip.NewWriter(&notTar)
	gz.Write([]byte("just text\n"))
	gz.Close()
	os.WriteFile(filepath.Join(ctxDir, "notatar.gz"), notTar.Bytes(), 0o644)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("remote\n"))
	}))
	defer srv.Close()

	img, err := buildInContext(t, cache, ctxDir, `FROM `+alpineECR+`
ARG NAME=world
COPY <<EOF /etc/greeting
hello ${NAME}
EOF
COPY <<'RAW' <<EOT /etc/hd/
keep ${NAME}
RAW
two
EOT
ADD app.tar.gz /opt/app/
ADD notatar.gz /opt/
ADD --checksum=sha256:`+sum("remote\n")+` `+srv.URL+`/files/remote.txt /opt/remote/
RUN <<EOF
echo "script $NAME" > /run-heredoc
EOF
RUN cat <<EOF > /run-inline
inline ${NAME}
EOF
RUN <<EOF
#!/bin/sh
echo shebang > /run-shebang
EOF
RUN ["/bin/sh", "-c", "echo exec > /run-exec"]
SHELL ["/bin/ash", "-o", "pipefail", "-c"]
RUN echo shelled | cat > /run-shell
CMD echo hi
`)
	if err != nil {
		t.Fatal(err)
	}
	l := img.layer
	files := map[string]string{
		"/etc/greeting":          "hello world\n",
		"/etc/hd/RAW":            "keep ${NAME}\n",
		"/etc/hd/EOT":            "two\n",
		"/opt/app/bin/tool":      "tool\n",
		"/opt/notatar.gz":        notTar.String(),
		"/opt/remote/remote.txt": "remote\n",
		"/run-heredoc":           "script world\n",
		"/run-inline":            "inline world\n",
		"/run-shebang":           "shebang\n",
		"/run-exec":              "exec\n",
		"/run-shell":             "shelled\n",
	}
	for p, want := range files {
		if l[p].Sum != sum(want) {
			t.Errorf("%s: want %q, layer has %+v", p, want, l[p])
		}
	}
	if e := l["/opt/app/bin/tool"]; e.UID != 1234 || e.Mode&0o777 != 0o755 {
		t.Errorf("ADD keeps the archive's owner and mode, got %+v", e)
	}
	if e := l["/opt/remote/remote.txt"]; e.Mode&0o777 != 0o600 {
		t.Errorf("ADD <url> writes mode 0600, got %o", e.Mode)
	}
	if got, want := img.config.Config.Cmd, []string{"/bin/ash", "-o", "pipefail", "-c", "echo hi"}; !reflect.DeepEqual(got, want) {
		t.Errorf("shell-form CMD runs under SHELL, got %v", got)
	}
}

func TestBuild_ShellAppliesToRun(t *testing.T) {
	cache := instructionsCache(t)
	_, err := buildInContext(t, cache, t.TempDir(), `FROM `+alpineECR+`
SHELL ["/bin/ash", "-o", "pipefail", "-c"]
RUN false | true
`)
	if err == nil || !strings.Contains(err.Error(), "RUN exited") {
		t.Fatalf("pipefail from SHELL must fail the RUN, got %v", err)
	}
}

func TestBuild_AddChecksumMismatchFails(t *testing.T) {
	cache := instructionsCache(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("x")) }))
	defer srv.Close()
	_, err := buildInContext(t, cache, t.TempDir(), `FROM `+alpineECR+`
ADD --checksum=sha256:`+sum("y")+` `+srv.URL+`/f /f
`)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("want a checksum mismatch, got %v", err)
	}
}
