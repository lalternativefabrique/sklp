package spacemanager

import (
	"strings"
	"testing"
)

func TestNamedSpacePlacesItsVolumesOnTheDeclaredDisk(t *testing.T) {
	cfg, err := Parse([]byte(`
services:
  postgres:
    image: postgres:18
    volumes: ["pg:/var/lib/postgresql/data", "logs:/logs:ro"]
  backup:
    image: pgbackrest:2
    volumes: ["pg:/var/lib/postgresql/data:ro"]
spaces:
  production:
    volumes:
      pg: {disk: local}
  staging: {}
`))
	if err != nil {
		t.Fatal(err)
	}
	prod, _, err := cfg.Resolve("production", "")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"postgres": {"pg:/var/lib/postgresql/data:disk=local", "logs:/logs:ro"},
		"backup":   {"pg:/var/lib/postgresql/data:ro,disk=local"},
	}
	for _, svc := range prod {
		if got := strings.Join(svc.Volumes, " "); got != strings.Join(want[svc.Name], " ") {
			t.Fatalf("%s volumes = %q, want %q", svc.Name, got, want[svc.Name])
		}
	}
	staging, _, err := cfg.Resolve("staging", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, svc := range staging {
		if strings.Contains(strings.Join(svc.Volumes, " "), "disk=") {
			t.Fatalf("staging %s got a disk: %v", svc.Name, svc.Volumes)
		}
	}
}

func TestSpaceVolumesMustNameAUsedVolumeAndADisk(t *testing.T) {
	base := "services:\n  db:\n    image: postgres:18\n    volumes: [\"pg:/data\"]\nspaces:\n  production:\n    volumes:\n"
	for name, body := range map[string]string{
		"unknown volume": "      other: {disk: local}\n",
		"empty disk":     "      pg: {}\n",
	} {
		if _, err := Parse([]byte(base + body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
