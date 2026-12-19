package sklet

import (
	"slices"
	"testing"
)

func TestNodeConfigExportsVolumeRoots(t *testing.T) {
	c := NodeConfig{Listen: ":6464", DataRoot: "/data/sklp", VolumeRoots: map[string]string{"local": "/srv/sklp-local", "bulk": "/mnt/bulk"}}
	if !slices.Contains(c.Environment(), "SKLP_VOLUME_ROOTS=bulk=/mnt/bulk,local=/srv/sklp-local") {
		t.Fatalf("env = %v", c.Environment())
	}
}

func TestNodeConfigRefusesABadVolumeRoot(t *testing.T) {
	for name, roots := range map[string]map[string]string{
		"relative path": {"local": "srv/sklp"},
		"comma in path": {"local": "/srv/a,b"},
		"bad name":      {"Local": "/srv/sklp"},
	} {
		c := NodeConfig{Listen: ":6464", VolumeRoots: roots}
		if err := c.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
