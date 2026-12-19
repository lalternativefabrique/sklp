package space

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func diskScope(t *testing.T) (spaceScope, string, string) {
	t.Helper()
	data, fast := t.TempDir(), t.TempDir()
	t.Setenv("SKLP_DATA_ROOT", data)
	t.Setenv("SKLP_VOLUME_ROOTS", "local="+fast)
	return newScope("shop", t.TempDir()), data, fast
}

func fill(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "PG_VERSION"), []byte("18"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestResolveVolumesPlacesADiskVolumeUnderThatRoot(t *testing.T) {
	scope, data, fast := diskScope(t)
	got, err := resolveVolumes([]string{"pg:/var/lib/postgresql/data:disk=local", "maps:/maps:ro"}, scope)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(fast, "spaces", "shop", "volumes", "pg"); got[0].Source != want {
		t.Fatalf("pg at %s, want %s", got[0].Source, want)
	}
	if want := filepath.Join(data, "spaces", "shop", "volumes", "maps"); got[1].Source != want || !got[1].ReadOnly {
		t.Fatalf("maps = %+v, want read-only at %s", got[1], want)
	}
}

func TestResolveVolumesRefusesAnEmptyVolumeWhileItsDataSitsOnAnotherDisk(t *testing.T) {
	scope, data, fast := diskScope(t)
	fill(t, filepath.Join(data, "spaces", "shop", "volumes", "pg"))

	_, err := resolveVolumes([]string{"pg:/var/lib/postgresql/data:disk=local"}, scope)
	if err == nil || !strings.Contains(err.Error(), "move-volume shop pg local") {
		t.Fatalf("err = %v, want a refusal naming move-volume", err)
	}
	if _, err := os.Stat(filepath.Join(fast, "spaces", "shop", "volumes", "pg")); !os.IsNotExist(err) {
		t.Fatal("an empty volume was created on the new disk")
	}
}

func TestResolveVolumesRefusesAnUnknownDisk(t *testing.T) {
	scope, _, _ := diskScope(t)
	if _, err := resolveVolumes([]string{"pg:/data:disk=nvme"}, scope); err == nil {
		t.Fatal("an undeclared disk was accepted")
	}
	if err := ValidateNamedVolume("pg:/data:disk=nvme"); err == nil {
		t.Fatal("ValidateNamedVolume accepted an undeclared disk")
	}
	if err := ValidateNamedVolume("pg:/data:ro,disk=local"); err != nil {
		t.Fatalf("ValidateNamedVolume refused a declared disk: %v", err)
	}
}

func TestMoveVolumeCopiesAndSetsTheOldCopyAside(t *testing.T) {
	scope, data, fast := diskScope(t)
	orig := subidCopyTree
	t.Cleanup(func() { subidCopyTree = orig })
	subidCopyTree = func(src, dst string) error { return os.CopyFS(dst, os.DirFS(src)) }

	from := filepath.Join(data, "spaces", "shop", "volumes", "pg")
	fill(t, from)
	sp := &Space{scope: scope}

	gotFrom, to, aside, err := sp.MoveVolume("pg", "local")
	if err != nil {
		t.Fatal(err)
	}
	if gotFrom != from || to != filepath.Join(fast, "spaces", "shop", "volumes", "pg") {
		t.Fatalf("from %s to %s", gotFrom, to)
	}
	if b, err := os.ReadFile(filepath.Join(to, "PG_VERSION")); err != nil || string(b) != "18" {
		t.Fatalf("data not copied: %q %v", b, err)
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Fatal("old copy still under the volume name")
	}
	if _, err := os.Stat(filepath.Join(aside, "PG_VERSION")); err != nil {
		t.Fatalf("old copy not kept: %v", err)
	}
	if _, err := resolveVolumes([]string{"pg:/var/lib/postgresql/data:disk=local"}, scope); err != nil {
		t.Fatalf("service refused after the move: %v", err)
	}

	if _, _, _, err := sp.MoveVolume("pg", "local"); !IsVolumeAlreadyThere(err) {
		t.Fatalf("second move: %v, want already there", err)
	}
}

func TestMoveVolumeNeverOverwritesData(t *testing.T) {
	scope, data, fast := diskScope(t)
	fill(t, filepath.Join(data, "spaces", "shop", "volumes", "pg"))
	fill(t, filepath.Join(fast, "spaces", "shop", "volumes", "pg"))
	sp := &Space{scope: scope}
	if _, _, _, err := sp.MoveVolume("pg", "local"); err == nil {
		t.Fatal("moved over a volume holding data")
	}
}

func TestConsistentVolumeDisksRefusesTwoDisksForOneVolume(t *testing.T) {
	err := ConsistentVolumeDisks(map[string][]string{
		"postgres": {"pg:/var/lib/postgresql/data:disk=local"},
		"backup":   {"pg:/var/lib/postgresql/data:ro"},
	})
	if err == nil {
		t.Fatal("two disks for one volume were accepted")
	}
	if err := ConsistentVolumeDisks(map[string][]string{
		"postgres": {"pg:/data:disk=local"},
		"backup":   {"pg:/data:ro,disk=local"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUnreadableVolumeCountsAsHoldingData(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a 0000 dir")
	}
	dir := filepath.Join(t.TempDir(), "pg")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if !holdsData(dir) {
		t.Fatal("an unreadable volume dir must count as holding data")
	}
	if holdsData(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("a missing dir holds no data")
	}
}
