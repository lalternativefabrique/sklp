package space

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/lalternativefabrique/sklp/internal/xdg"
)

func (s spaceScope) volumesRootOn(disk string) (string, error) {
	if disk == "" {
		return s.volumesRoot(), nil
	}
	root, ok := xdg.VolumeRoot(disk)
	if !ok {
		return "", fmt.Errorf("disk %q is not declared by this node (volume_roots in its node config)", disk)
	}
	return s.volumesUnder(root), nil
}

func (s spaceScope) volumesUnder(root string) string {
	if s.standalone() {
		return filepath.Join(root, "volumes")
	}
	return filepath.Join(root, spacesDirName, s.name, "volumes")
}

type diskVolumesRoot struct {
	disk string
	path string
}

// volumeRoots lists every place this space may keep a named volume: the
// default root first, then each disk the node declares.
func (s spaceScope) volumeRoots() []diskVolumesRoot {
	roots := []diskVolumesRoot{{path: s.volumesRoot()}}
	disks := xdg.VolumeRoots()
	names := make([]string, 0, len(disks))
	for name := range disks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		roots = append(roots, diskVolumesRoot{disk: name, path: s.volumesUnder(disks[name])})
	}
	return roots
}

func diskLabel(disk string) string {
	if disk == "" {
		return "the default disk"
	}
	return "disk " + disk
}

// holdsData counts a volume dir it cannot read as holding data: a subuid-owned
// 0700 volume is unreadable from outside the space's namespace.
func holdsData(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return len(entries) > 0
}

// refuseVolumeOnOtherDisk keeps a service from starting on an empty volume
// while its data sits on another disk: a database would initialise a fresh
// cluster there and look healthy.
func refuseVolumeOnOtherDisk(scope spaceScope, vm volumeMount) error {
	name := filepath.Base(vm.hostPath)
	for _, r := range scope.volumeRoots() {
		other := filepath.Join(r.path, name)
		if other == vm.hostPath || !holdsData(other) {
			continue
		}
		if holdsData(vm.hostPath) {
			return fmt.Errorf("volume %q holds data on both %s and %s; keep one", name, diskLabel(vm.disk), diskLabel(r.disk))
		}
		return fmt.Errorf("volume %q holds its data on %s but is declared on %s; stop the space and run `sklet space move-volume %s %s %s`",
			name, diskLabel(r.disk), diskLabel(vm.disk), scope.name, name, diskArg(vm.disk))
	}
	return nil
}

func diskArg(disk string) string {
	if disk == "" {
		return "default"
	}
	return disk
}

// MoveVolume copies a stopped space's named volume to another disk, ownership
// and modes included, then sets the old copy aside next to it. The old copy is
// never deleted: removing it is the operator's call once the service runs.
func (s *Space) MoveVolume(name, disk string) (from, to, setAside string, err error) {
	if !volumeNameRE.MatchString(name) {
		return "", "", "", fmt.Errorf("invalid volume name %q", name)
	}
	if disk == "default" {
		disk = ""
	}
	target, err := s.scope.volumesRootOn(disk)
	if err != nil {
		return "", "", "", err
	}
	to = filepath.Join(target, name)
	for _, r := range s.scope.volumeRoots() {
		cand := filepath.Join(r.path, name)
		if cand != to && holdsData(cand) {
			if from != "" {
				return "", "", "", fmt.Errorf("volume %q holds data on more than one other disk (%s, %s)", name, from, cand)
			}
			from = cand
		}
	}
	if from == "" {
		if holdsData(to) {
			return "", to, "", errAlreadyThere
		}
		return "", "", "", fmt.Errorf("volume %q has no data on any disk of this node", name)
	}
	if holdsData(to) {
		return "", "", "", fmt.Errorf("volume %q already holds data on %s; it is not overwritten", name, diskLabel(disk))
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		return "", "", "", err
	}
	if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", "", err
	}
	staging := filepath.Join(target, "."+name+".incoming")
	if err := subidRemoveAll(staging); err != nil {
		return "", "", "", fmt.Errorf("clear %s: %w", staging, err)
	}
	if err := subidCopyTree(from, staging); err != nil {
		return "", "", "", fmt.Errorf("copy %s to %s: %w", from, staging, err)
	}
	if err := os.Rename(staging, to); err != nil {
		return "", "", "", err
	}
	setAside = filepath.Join(filepath.Dir(from), "."+name+".moved-"+time.Now().UTC().Format("20060102T150405"))
	if err := os.Rename(from, setAside); err != nil {
		return from, to, "", fmt.Errorf("copied, but setting the old copy aside failed: %w", err)
	}
	return from, to, setAside, nil
}

var errAlreadyThere = errors.New("volume already on that disk")

func IsVolumeAlreadyThere(err error) bool { return errors.Is(err, errAlreadyThere) }

// ConsistentVolumeDisks refuses a manifest where two services mount the same
// named volume from different disks: each would get its own copy.
func ConsistentVolumeDisks(volumesBySvc map[string][]string) error {
	services := make([]string, 0, len(volumesBySvc))
	for svc := range volumesBySvc {
		services = append(services, svc)
	}
	sort.Strings(services)
	first := map[string]string{}
	disk := map[string]string{}
	for _, svc := range services {
		for _, e := range volumesBySvc[svc] {
			vm, err := parseVolumeOn(e, func(string) (string, error) { return "/", nil })
			if err != nil || !vm.named {
				continue
			}
			name := filepath.Base(vm.hostPath)
			if prev, seen := first[name]; seen && disk[name] != vm.disk {
				return fmt.Errorf("volume %q is on %s for %q but on %s for %q", name, diskLabel(disk[name]), prev, diskLabel(vm.disk), svc)
			}
			if _, seen := first[name]; !seen {
				first[name], disk[name] = svc, vm.disk
			}
		}
	}
	return nil
}
