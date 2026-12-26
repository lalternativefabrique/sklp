//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lalternativefabrique/sklp/internal/cli"
	"github.com/lalternativefabrique/sklp/internal/plan"
	"github.com/lalternativefabrique/sklp/space"
)

func imageListCommand() cli.Command {
	return cli.Command{
		Name:    "list",
		Aliases: []string{"ls"},
		Short:   "List the images and CI runners cached on this machine, by system (dev+ci, publish, ci runner)",
		Flags: []cli.Flag{
			{Name: "unused", Type: cli.StringFlag, Usage: "only those not used for this long, e.g. 7d or 36h"},
		},
		Run: func(_ context.Context, args cli.Args) int {
			unused, err := parseAge(args.String("unused"))
			if err != nil {
				fmt.Fprintf(os.Stderr, "sklp image list: %v\n", err)
				return 2
			}
			imgs, err := space.ListCachedImages(plan.NativeImageCacheRoot())
			if err != nil {
				fmt.Fprintf(os.Stderr, "sklp image list: %v\n", err)
				return 1
			}
			printImages(os.Stdout, filterUnused(imgs, unused, time.Now()))
			return 0
		},
	}
}

func imageRmCommand() cli.Command {
	return cli.Command{
		Name:        "rm",
		Short:       "Remove cached images or CI runners by id or tag (see sklp image list)",
		Positionals: []cli.Positional{{Name: "id-or-tag", Variadic: true}},
		Flags: []cli.Flag{
			{Name: "unused", Type: cli.StringFlag, Usage: "remove every image not used for this long, e.g. 14d"},
			{Name: "dry-run", Type: cli.BoolFlag, Usage: "print what would be removed, delete nothing"},
			{Name: "force", Type: cli.BoolFlag, Usage: "skip the confirmation prompt of --unused", Aliases: []string{"f"}},
		},
		Run: func(_ context.Context, args cli.Args) int {
			return runImageRm(os.Stdout, os.Stdin, args.Positionals(), args.String("unused"), args.Bool("dry-run"), args.Bool("force"))
		},
	}
}

func runImageRm(out io.Writer, in io.Reader, names []string, unusedFlag string, dryRun, force bool) int {
	unused, err := parseAge(unusedFlag)
	if err != nil {
		fmt.Fprintf(out, "sklp image rm: %v\n", err)
		return 2
	}
	if len(names) == 0 && unused == 0 {
		fmt.Fprintln(out, "sklp image rm: name an id or tag from `sklp image list`, or pass --unused <age>")
		return 2
	}
	imgs, err := space.ListCachedImages(plan.NativeImageCacheRoot())
	if err != nil {
		fmt.Fprintf(out, "sklp image rm: %v\n", err)
		return 1
	}
	var targets []space.CachedImage
	rc := 0
	for _, n := range names {
		match := matchImages(imgs, n)
		if len(match) == 0 {
			fmt.Fprintf(out, "sklp image rm: no cached image matches %q\n", n)
			rc = 1
		}
		targets = append(targets, match...)
	}
	if unused > 0 {
		for _, img := range filterUnused(imgs, unused, time.Now()) {
			if !img.InUse {
				targets = append(targets, img)
			}
		}
		if len(targets) > 0 && !dryRun && !force {
			printImages(out, targets)
			if !confirmDestructive(out, in) {
				fmt.Fprintln(out, "aborted.")
				return 0
			}
		}
	}
	seen := map[string]bool{}
	var freed int64
	for _, img := range targets {
		key := string(img.Store) + img.Digest
		if seen[key] {
			continue
		}
		seen[key] = true
		label := fmt.Sprintf("%s %s (%s, %s)", img.ID(), img.Name(), img.Store, humanBytes(img.Size))
		if dryRun {
			fmt.Fprintf(out, "would remove %s\n", label)
			continue
		}
		if err := space.RemoveCachedImage(img); err != nil {
			if errors.Is(err, space.ErrImageInUse) {
				fmt.Fprintf(out, "kept %s: in use\n", label)
			} else {
				fmt.Fprintf(out, "sklp image rm: %s: %v\n", label, err)
			}
			rc = 1
			continue
		}
		freed += img.Size
		fmt.Fprintf(out, "removed %s\n", label)
	}
	if !dryRun && freed > 0 {
		fmt.Fprintf(out, "freed %s\n", humanBytes(freed))
	}
	return rc
}

// matchImages resolves an rm argument: an id prefix (at least 6 characters)
// or a tag as list prints it. A tag can match one image in each store.
func matchImages(imgs []space.CachedImage, name string) []space.CachedImage {
	var out []space.CachedImage
	for _, img := range imgs {
		if len(name) >= 6 && strings.HasPrefix(img.Digest, name) {
			out = append(out, img)
			continue
		}
		for _, r := range img.Refs {
			if r == name {
				out = append(out, img)
				break
			}
		}
	}
	return out
}

func filterUnused(imgs []space.CachedImage, age time.Duration, now time.Time) []space.CachedImage {
	if age <= 0 {
		return imgs
	}
	var out []space.CachedImage
	for _, img := range imgs {
		if now.Sub(img.LastUsed) >= age {
			out = append(out, img)
		}
	}
	return out
}

// parseAge accepts a Go duration or a whole number of days ("7d").
func parseAge(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid age %q (want e.g. 7d or 36h)", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid age %q (want e.g. 7d or 36h)", s)
	}
	return d, nil
}

func printImages(out io.Writer, imgs []space.CachedImage) {
	stores := map[string][]space.ImageStore{}
	for _, img := range imgs {
		if img.Store != space.StoreRunner {
			stores[img.Digest] = append(stores[img.Digest], img.Store)
		}
	}
	totals := map[space.ImageStore]int64{}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tIMAGE\tSYSTEM\tSIZE\tLAST USED\tREPOS")
	for _, img := range imgs {
		totals[img.Store] += img.Size
		name := img.Name()
		if extra := len(img.Refs) - 1; extra > 0 {
			name += fmt.Sprintf(" (+%d tags)", extra)
		}
		system := string(img.Store)
		if len(stores[img.Digest]) > 1 {
			system += " (also in the other store)"
		}
		if img.InUse {
			system += ", in use"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", img.ID(), name, system, humanBytes(img.Size), img.LastUsed.Local().Format("2006-01-02 15:04"), repoList(img.Users))
	}
	tw.Flush()
	fmt.Fprintf(out, "\ndev+ci %s · publish %s · ci runner %s. REPOS fills in as repositories use the images.\n",
		humanBytes(totals[space.StoreRuntime]), humanBytes(totals[space.StorePublish]), humanBytes(totals[space.StoreRunner]))
}

func repoList(users map[string]time.Time) string {
	if len(users) == 0 {
		return "-"
	}
	names := make([]string, 0, len(users))
	for n := range users {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return users[names[i]].After(users[names[j]]) })
	return strings.Join(names, ", ")
}
