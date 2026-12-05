//go:build linux

package imagebuild

import (
	"archive/tar"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestRelinkTar_TiesASplitGroupBackTogether(t *testing.T) {
	var in bytes.Buffer
	tw := tar.NewWriter(&in)
	for _, name := range []string{"./etc/passwd", "./data/link", "./other"} {
		body := "root\n"
		if name == "./other" {
			body = "x\n"
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body)), PAXRecords: map[string]string{"SCHILY.xattr.user.k": "v"}}); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(tw, body)
	}
	_ = tw.Close()

	groups := map[string]string{"./etc/passwd": "0:42", "./data/link": "0:42"}
	if !needsRelink(groups) || needsRelink(map[string]string{"./a": "1:7"}) {
		t.Fatal("needsRelink must fire only for a group with several paths")
	}
	var out bytes.Buffer
	if err := relinkTar(&in, &out, groups); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&out)
	got := map[string]*tar.Header{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		h.Size = int64(len(b))
		got[h.Name] = h
	}
	if h := got["./data/link"]; h == nil || h.Typeflag != tar.TypeLink || h.Linkname != "./etc/passwd" {
		t.Errorf("the second member must become a link to the first, got %+v", h)
	}
	if h := got["./etc/passwd"]; h == nil || h.Typeflag != tar.TypeReg || h.Size != 5 || h.PAXRecords["SCHILY.xattr.user.k"] != "v" {
		t.Errorf("the first member keeps its body and xattrs, got %+v", h)
	}
	if h := got["./other"]; h == nil || h.Typeflag != tar.TypeReg || !strings.HasPrefix(h.Name, "./") {
		t.Errorf("files outside a group pass through, got %+v", h)
	}
}

func TestRelinkTar_FailsInsteadOfHangingOnACorruptStream(t *testing.T) {
	err := relinkTar(strings.NewReader(strings.Repeat("garbage", 200)), io.Discard, map[string]string{})
	if err == nil {
		t.Fatal("a corrupt stream must fail")
	}
}
