//go:build linux

package imagebuild

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveOwner(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte("root:x:0:0::/root:/bin/sh\nnode:x:1000:1000::/home/node:/bin/sh\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "etc", "group"), []byte("root:x:0:\nstaff:x:50:\n"), 0o644)
	cases := map[string][2]int{"node": {1000, 1000}, "node:staff": {1000, 50}, "42": {42, 42}, "42:7": {42, 7}, "0:staff": {0, 50}}
	for spec, want := range cases {
		uid, gid, err := resolveOwner(root, spec)
		if err != nil || uid != want[0] || gid != want[1] {
			t.Errorf("%s -> %d:%d %v, want %d:%d", spec, uid, gid, err, want[0], want[1])
		}
	}
	if _, _, err := resolveOwner(root, "ghost"); err == nil {
		t.Error("an unknown user must fail the COPY, as Docker does")
	}
}
