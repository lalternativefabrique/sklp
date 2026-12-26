package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lalternativefabrique/sklp/cmd/sklp/internal/apiclient"
	"github.com/lalternativefabrique/sklp/internal/cli"
)

type imageWatchItem struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	ImageRepo     string     `json:"image_repo"`
	Service       string     `json:"service"`
	NodeSpace     string     `json:"node_space"`
	Enabled       bool       `json:"enabled"`
	CurrentTag    string     `json:"current_tag,omitempty"`
	HeldTag       string     `json:"held_tag,omitempty"`
	PinnedTag     string     `json:"pinned_tag,omitempty"`
	Status        string     `json:"status"`
	LastError     string     `json:"last_error,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
	LastRolledAt  *time.Time `json:"last_rolled_at,omitempty"`
}

type imageWatchRoll struct {
	FromTag      string     `json:"from_tag,omitempty"`
	ToTag        string     `json:"to_tag"`
	Result       string     `json:"result"`
	ErrorMessage string     `json:"error_message,omitempty"`
	LogTail      string     `json:"log_tail,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

type imageWatchPoller struct {
	State     string `json:"state"`
	LastError string `json:"last_error,omitempty"`
}

type imageWatchCheck struct {
	Found bool   `json:"found"`
	Tag   string `json:"tag,omitempty"`
}

func imageWatchCommand() cli.Command {
	run := func(fn func(context.Context, *issueIO, cli.Args) error) func(context.Context, cli.Args) int {
		return func(ctx context.Context, args cli.Args) int {
			if err := fn(ctx, defaultIssueIO(), args); err != nil {
				fmt.Fprintln(os.Stderr, "sklp image-watch:", err)
				return 1
			}
			return 0
		}
	}
	namePos := []cli.Positional{{Name: "name", Required: true}}
	return cli.Command{
		Name:  "image-watch",
		Short: "Inspect the registry watches core reconciles from .sklp/image-watches.yaml",
		Sub: []cli.Command{
			{Name: "ls", Short: "List a stack's image watches with their current tag and last poll", Flags: imageWatchFlags(), Run: run(imageWatchList)},
			{Name: "rolls", Short: "Show the roll history of one watch", Flags: imageWatchRollsFlags(), Positionals: namePos, Run: run(imageWatchRolls)},
			{Name: "check", Short: "Poll a watch's registry now instead of waiting for the next tick", Flags: imageWatchFlags(), Positionals: namePos, Run: run(imageWatchCheckNow)},
		},
	}
}

func imageWatchFlags() []cli.Flag {
	return []cli.Flag{
		issueProjectFlag,
		{Name: "stack", Type: cli.StringFlag, Usage: "stack id (default: the stack of --project)"},
		issueJSONFlag,
	}
}

func imageWatchRollsFlags() []cli.Flag {
	return append(imageWatchFlags(),
		cli.Flag{Name: "limit", Type: cli.IntFlag, IntDefault: 10, Usage: "number of rolls to show"},
		cli.Flag{Name: "log", Type: cli.BoolFlag, Usage: "print the log tail of every listed roll, not only of the latest one when it failed or rolled back"},
	)
}

func imageWatchStack(ctx context.Context, args cli.Args) (*apiclient.Client, string, error) {
	client, err := resolveClient()
	if err != nil {
		return nil, "", err
	}
	stackID, err := resolveStackID(ctx, client, args.String("stack"), pickProject(args.String("project")))
	if err != nil {
		return nil, "", err
	}
	return client, stackID, nil
}

func fetchImageWatches(ctx context.Context, client *apiclient.Client, stackID string) ([]byte, []imageWatchItem, error) {
	body, status, err := client.Get(ctx, "/api/stacks/"+url.PathEscape(stackID)+"/image-watches")
	if err != nil {
		return nil, nil, wrapAPIError(err, status)
	}
	var items []imageWatchItem
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, nil, fmt.Errorf("parse watches: %w", err)
	}
	return body, items, nil
}

func findImageWatch(items []imageWatchItem, ref string) (imageWatchItem, error) {
	for _, it := range items {
		if it.Name == ref || it.ID == ref {
			return it, nil
		}
	}
	var prefixed []imageWatchItem
	for _, it := range items {
		if strings.HasPrefix(it.ID, ref) {
			prefixed = append(prefixed, it)
		}
	}
	switch len(prefixed) {
	case 1:
		return prefixed[0], nil
	case 0:
		names := make([]string, 0, len(items))
		for _, it := range items {
			names = append(names, it.Name)
		}
		sort.Strings(names)
		return imageWatchItem{}, fmt.Errorf("no image watch %q in this stack (have: %s)", ref, strings.Join(names, ", "))
	default:
		return imageWatchItem{}, fmt.Errorf("id prefix %q matches %d watches", ref, len(prefixed))
	}
}

func imageWatchList(ctx context.Context, iio *issueIO, args cli.Args) error {
	client, stackID, err := imageWatchStack(ctx, args)
	if err != nil {
		return err
	}
	body, items, err := fetchImageWatches(ctx, client, stackID)
	if err != nil {
		return err
	}
	if args.Bool("json") {
		return writeRawJSON(iio.Stdout, body)
	}
	fillErrorFromLastRoll(ctx, client, stackID, items)
	if err := renderImageWatches(iio.Stdout, items, time.Now()); err != nil {
		return err
	}
	warnIfPollerDown(ctx, client, iio.Stderr)
	return nil
}

// fillErrorFromLastRoll covers core leaving last_error empty on a watch whose
// roll failed: the reason then only lives on the roll row.
func fillErrorFromLastRoll(ctx context.Context, client *apiclient.Client, stackID string, items []imageWatchItem) {
	for i := range items {
		it := &items[i]
		if it.LastError != "" || it.Status != "failed" {
			continue
		}
		body, _, err := client.Get(ctx, fmt.Sprintf("/api/stacks/%s/image-watches/%s/rolls?limit=1",
			url.PathEscape(stackID), url.PathEscape(it.ID)))
		if err != nil {
			continue
		}
		var rolls []imageWatchRoll
		if json.Unmarshal(body, &rolls) != nil || len(rolls) == 0 || !rollWentWrong(rolls[0]) {
			continue
		}
		it.LastError = "last roll: " + emptyDash(rolls[0].ErrorMessage)
	}
}

func warnIfPollerDown(ctx context.Context, client *apiclient.Client, w io.Writer) {
	body, _, err := client.Get(ctx, "/api/image-watch-poller/status")
	if err != nil {
		return
	}
	var p imageWatchPoller
	if json.Unmarshal(body, &p) != nil || p.State == "" || p.State == "running" {
		return
	}
	msg := "warning: core's image-watch poller is " + p.State + ", no watch is being polled"
	if p.LastError != "" {
		msg += " (" + p.LastError + ")"
	}
	fmt.Fprintln(w, msg)
}

func renderImageWatches(w io.Writer, items []imageWatchItem, now time.Time) error {
	sort.SliceStable(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSERVICE\tSPACE\tTAG\tSTATUS\tCHECKED\tROLLED\tERROR")
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			it.Name,
			emptyDash(it.Service),
			emptyDash(it.NodeSpace),
			emptyDash(it.CurrentTag),
			imageWatchStatus(it),
			sinceOrDash(it.LastCheckedAt, now),
			sinceOrDash(it.LastRolledAt, now),
			emptyDash(oneLine(it.LastError, 80)),
		)
	}
	return tw.Flush()
}

func imageWatchStatus(it imageWatchItem) string {
	status := emptyDash(it.Status)
	if !it.Enabled {
		status = "disabled"
	}
	switch {
	case it.PinnedTag != "":
		status += " (pinned " + it.PinnedTag + ")"
	case it.HeldTag != "":
		status += " (held " + it.HeldTag + ")"
	}
	return status
}

func imageWatchRolls(ctx context.Context, iio *issueIO, args cli.Args) error {
	ref := firstArg(args, 0)
	if ref == "" {
		return errors.New("usage: sklp image-watch rolls <name> [flags]")
	}
	client, stackID, err := imageWatchStack(ctx, args)
	if err != nil {
		return err
	}
	_, items, err := fetchImageWatches(ctx, client, stackID)
	if err != nil {
		return err
	}
	watch, err := findImageWatch(items, ref)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/stacks/%s/image-watches/%s/rolls?limit=%d",
		url.PathEscape(stackID), url.PathEscape(watch.ID), args.Int("limit"))
	body, status, err := client.Get(ctx, path)
	if err != nil {
		return wrapAPIError(err, status)
	}
	if args.Bool("json") {
		return writeRawJSON(iio.Stdout, body)
	}
	var rolls []imageWatchRoll
	if err := json.Unmarshal(body, &rolls); err != nil {
		return fmt.Errorf("parse rolls: %w", err)
	}
	return renderImageWatchRolls(iio.Stdout, watch, rolls, args.Bool("log"))
}

func renderImageWatchRolls(w io.Writer, watch imageWatchItem, rolls []imageWatchRoll, allLogs bool) error {
	fmt.Fprintf(w, "%s  %s → %s/%s  tag %s  %s\n\n",
		watch.Name, watch.ImageRepo, emptyDash(watch.NodeSpace), watch.Service,
		emptyDash(watch.CurrentTag), imageWatchStatus(watch))
	if len(rolls) == 0 {
		fmt.Fprintln(w, "no roll yet")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "STARTED\tFROM\tTO\tRESULT\tTOOK\tERROR")
	for _, r := range rolls {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			r.CreatedAt.Local().Format("2006-01-02 15:04:05"),
			emptyDash(r.FromTag),
			r.ToTag,
			r.Result,
			rollDuration(r),
			emptyDash(oneLine(r.ErrorMessage, 80)),
		)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for i, r := range rolls {
		if r.LogTail == "" {
			continue
		}
		if !allLogs && (i != 0 || !rollWentWrong(r)) {
			continue
		}
		fmt.Fprintf(w, "\n--- %s → %s (%s) log tail ---\n%s\n",
			emptyDash(r.FromTag), r.ToTag, r.Result, strings.TrimRight(r.LogTail, "\n"))
	}
	return nil
}

func imageWatchCheckNow(ctx context.Context, iio *issueIO, args cli.Args) error {
	ref := firstArg(args, 0)
	if ref == "" {
		return errors.New("usage: sklp image-watch check <name> [flags]")
	}
	client, stackID, err := imageWatchStack(ctx, args)
	if err != nil {
		return err
	}
	_, items, err := fetchImageWatches(ctx, client, stackID)
	if err != nil {
		return err
	}
	watch, err := findImageWatch(items, ref)
	if err != nil {
		return err
	}
	body, status, err := client.Post(ctx,
		"/api/stacks/"+url.PathEscape(stackID)+"/image-watches/"+url.PathEscape(watch.ID)+"/check", nil)
	if err != nil {
		return wrapAPIError(err, status)
	}
	if args.Bool("json") {
		return writeRawJSON(iio.Stdout, body)
	}
	var res imageWatchCheck
	if err := json.Unmarshal(body, &res); err != nil {
		return fmt.Errorf("parse check: %w", err)
	}
	switch {
	case !res.Found:
		fmt.Fprintf(iio.Stdout, "%s: no tag in %s matches the watch's pattern\n", watch.Name, watch.ImageRepo)
	case res.Tag == watch.CurrentTag:
		fmt.Fprintf(iio.Stdout, "%s: up to date on %s\n", watch.Name, res.Tag)
	default:
		fmt.Fprintf(iio.Stdout, "%s: newest tag %s (running %s); the poller rolls it\n",
			watch.Name, res.Tag, emptyDash(watch.CurrentTag))
	}
	return nil
}

func writeRawJSON(w io.Writer, body []byte) error {
	if _, err := w.Write(body); err != nil {
		return err
	}
	if len(body) > 0 && body[len(body)-1] != '\n' {
		_, err := fmt.Fprintln(w)
		return err
	}
	return nil
}

func sinceOrDash(t *time.Time, now time.Time) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	d := now.Sub(*t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func rollWentWrong(r imageWatchRoll) bool {
	return r.Result == "failed" || r.Result == "rolled_back"
}

func rollDuration(r imageWatchRoll) string {
	if r.FinishedAt == nil {
		return "-"
	}
	return r.FinishedAt.Sub(r.CreatedAt).Round(time.Second).String()
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		return s[:max] + "…"
	}
	return s
}
