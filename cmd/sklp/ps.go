package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lalternativefabrique/sklp/internal/cli"
	"github.com/lalternativefabrique/sklp/pipeline/runrec"
)

func psCommand() cli.Command {
	return cli.Command{
		Name:  "ps",
		Short: "List the pipelines running on this machine (CI, publish, release…) and follow their log",
		Long: "Every `sklp run` records itself while it runs, including the ones that start no space, such as a publish.\n\n" +
			"  sklp ps               running pipelines: task, repository, current step, duration\n" +
			"  sklp ps <id|task>     print that run's log; -f follows it until the run ends",
		Positionals: []cli.Positional{{Name: "run"}},
		Flags: []cli.Flag{
			jsonFlag,
			{Name: "follow", Type: cli.BoolFlag, Usage: "keep printing the log until the run ends", Aliases: []string{"f"}},
		},
		Run: func(ctx context.Context, args cli.Args) int {
			runs := runrec.List()
			if pos := args.Positionals(); len(pos) > 0 && pos[0] != "" {
				rec, err := pickRun(runs, pos[0])
				if err != nil {
					fmt.Fprintf(os.Stderr, "sklp ps: %v\n", err)
					return 1
				}
				return printRunLog(ctx, os.Stdout, rec, args.Bool("follow"))
			}
			if args.Bool("json") {
				if runs == nil {
					runs = []runrec.Record{}
				}
				return writeJSON(os.Stdout, "sklp ps", runs)
			}
			printRuns(os.Stdout, runs, time.Now())
			return 0
		},
	}
}

func printRuns(out io.Writer, runs []runrec.Record, now time.Time) {
	if len(runs) == 0 {
		fmt.Fprintln(out, "No pipeline running.")
		return
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTASK\tREPO\tSTEP\tRUNNING FOR")
	for _, r := range runs {
		step := r.Step
		if step == "" {
			step = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.ID, r.Task, filepath.Base(r.Repo), step, now.Sub(r.Started).Round(time.Second))
	}
	tw.Flush()
}

func pickRun(runs []runrec.Record, key string) (runrec.Record, error) {
	var hits []runrec.Record
	for _, r := range runs {
		if r.ID == key || strings.HasPrefix(r.ID, key) || r.Task == key {
			hits = append(hits, r)
		}
	}
	switch len(hits) {
	case 0:
		return runrec.Record{}, fmt.Errorf("no running pipeline matches %q (sklp ps lists them)", key)
	case 1:
		return hits[0], nil
	}
	return runrec.Record{}, fmt.Errorf("%q matches %d running pipelines, give its id", key, len(hits))
}

func printRunLog(ctx context.Context, out io.Writer, rec runrec.Record, follow bool) int {
	if rec.Log == "" {
		fmt.Fprintln(os.Stderr, "sklp ps: this run has no log file")
		return 1
	}
	f, err := os.Open(rec.Log)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sklp ps: %v\n", err)
		return 1
	}
	defer f.Close()
	for {
		if _, err := io.Copy(out, f); err != nil && !errors.Is(err, io.EOF) {
			fmt.Fprintf(os.Stderr, "sklp ps: %v\n", err)
			return 1
		}
		if !follow || !stillRunning(rec.ID) {
			if follow {
				_, _ = io.Copy(out, f)
			}
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func stillRunning(id string) bool {
	for _, r := range runrec.List() {
		if r.ID == id {
			return true
		}
	}
	return false
}
