package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/lalternativefabrique/sklp/internal/cli"
	"github.com/lalternativefabrique/sklp/internal/xdg"
	"github.com/lalternativefabrique/sklp/sklet"
	"github.com/lalternativefabrique/sklp/space"
	"github.com/lalternativefabrique/sklp/spacemanager/control"
)

func spaceCommand() cli.Command {
	return cli.Command{
		Name:  "space",
		Short: "Operate one space of this node",
		Sub: []cli.Command{
			{
				Name:  "move-volume",
				Short: "Copy a stopped space's named volume to another disk of this node (default or a volume_roots name); the old copy is set aside, never deleted",
				Run: func(ctx context.Context, args cli.Args) int {
					pos := args.Positionals()
					if len(pos) != 3 {
						fmt.Fprintln(os.Stderr, "usage: sklet space move-volume <space> <volume> <disk|default>")
						return 2
					}
					name, volume, disk := pos[0], pos[1], pos[2]
					if reason := spaceStillRuns(name); reason != "" {
						fmt.Fprintf(os.Stderr, "sklet space move-volume: %s; stop the space first (sklp deploy delete -space %s, without -v, keeps its volumes)\n", reason, name)
						return 1
					}
					if err := inheritNodeDataRoot(); err != nil {
						fmt.Fprintln(os.Stderr, "sklet space move-volume:", err)
						return 1
					}
					sp, err := space.NewSpace(name)
					if err != nil {
						fmt.Fprintln(os.Stderr, "sklet space move-volume:", err)
						return 1
					}
					fmt.Printf("%s: copying volume %s to disk %s…\n", name, volume, disk)
					from, to, aside, err := sp.MoveVolume(volume, disk)
					if space.IsVolumeAlreadyThere(err) {
						fmt.Printf("%s: volume %s is already on disk %s (%s)\n", name, volume, disk, to)
						return 0
					}
					if err != nil {
						fmt.Fprintln(os.Stderr, "sklet space move-volume:", err)
						return 1
					}
					fmt.Printf("%s: volume %s moved\n  from %s\n  to   %s\n  old copy kept at %s (remove it once the service runs)\n", name, volume, from, to, aside)
					return 0
				},
			},
			{
				Name:  "migrate-owner",
				Short: "Hand a stopped space's volumes to its own root (child user namespace), or back with --back; only the operator's files move",
				Flags: []cli.Flag{
					{Name: "back", Type: cli.BoolFlag, Usage: "hand the volumes back to the operator (return to the shared user namespace)"},
				},
				Run: func(ctx context.Context, args cli.Args) int {
					pos := args.Positionals()
					if len(pos) != 1 || pos[0] == "" {
						fmt.Fprintln(os.Stderr, "usage: sklet space migrate-owner [--back] <space>")
						return 2
					}
					name := pos[0]
					if reason := spaceMayBeRunning(name); reason != "" {
						fmt.Fprintf(os.Stderr, "sklet space migrate-owner: %s; stop it first (a running service would keep writing as the old owner)\n", reason)
						return 1
					}
					if err := inheritNodeDataRoot(); err != nil {
						fmt.Fprintln(os.Stderr, "sklet space migrate-owner:", err)
						return 1
					}
					sp, err := space.NewSpace(name)
					if err != nil {
						fmt.Fprintln(os.Stderr, "sklet space migrate-owner:", err)
						return 1
					}
					moved, err := sp.MigrateVolumeOwner(args.Bool("back"))
					for _, v := range moved {
						fmt.Printf("%s: volume %s migrated\n", name, v)
					}
					if err != nil {
						fmt.Fprintln(os.Stderr, "sklet space migrate-owner:", err)
						return 1
					}
					if len(moved) == 0 {
						fmt.Printf("%s: no named volume\n", name)
					}
					return 0
				},
			},
		},
	}
}

// inheritNodeDataRoot resolves the data disk the agent keeps volumes on, the
// way the agent learns it: the environment, then node.yaml (ADR-020), then
// the environment of the agent's unit for a node configured before it.
func inheritNodeDataRoot() error {
	inheritNodeEnv(xdg.VolumeRootsEnv, func(c *sklet.NodeConfig) string { return xdg.FormatVolumeRoots(c.VolumeRoots) })
	inheritNodeEnv(xdg.DataRootEnv, func(c *sklet.NodeConfig) string { return c.DataRoot })
	return nil
}

func inheritNodeEnv(key string, fromConfig func(*sklet.NodeConfig) string) {
	if os.Getenv(key) != "" {
		return
	}
	if cfg, err := sklet.LoadNodeConfig(sklet.NodeConfigPath()); err == nil {
		if v := fromConfig(cfg); v != "" {
			_ = os.Setenv(key, v)
			return
		}
	}
	out, err := exec.Command("systemctl", "--user", "show", "-p", "Environment", "--value", "sklet-agent").Output()
	if err != nil {
		return
	}
	for _, kv := range strings.Fields(string(out)) {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			_ = os.Setenv(key, v)
			return
		}
	}
}

// spaceStillRuns names what still runs in this one space, or "" when nothing
// does. It fails closed: a state it cannot read counts as running.
func spaceStillRuns(name string) string {
	if pid, err := control.ReadSupervisorPid(name); err == nil && control.ProcessAlive(pid) {
		return fmt.Sprintf("its supervisor (pid %d) is alive", pid)
	}
	containers, err := space.ListDeployContainers(name)
	if err != nil {
		return fmt.Sprintf("its containers cannot be listed (%v)", err)
	}
	for _, c := range containers {
		if c.Status == "running" || c.Status == "created" || c.Status == "paused" {
			return fmt.Sprintf("container %s is %s", c.ID, c.Status)
		}
	}
	return ""
}

// spaceMayBeRunning names what still runs the space, or "" when nothing does:
// the node agent (it supervises every space of the node) or a standalone
// `sklet apply` supervisor.
func spaceMayBeRunning(name string) string {
	if out, err := exec.Command("systemctl", "--user", "is-active", "sklet-agent").Output(); err == nil && strings.TrimSpace(string(out)) == "active" {
		return "sklet-agent is active"
	}
	if pid, err := control.ReadSupervisorPid(name); err == nil {
		if control.ProcessAlive(pid) {
			return fmt.Sprintf("its supervisor (pid %d) is alive", pid)
		}
	}
	return ""
}
