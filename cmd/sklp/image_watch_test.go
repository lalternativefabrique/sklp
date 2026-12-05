package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lalternativefabrique/sklp/internal/cli"
)

func imageWatchArgs(t *testing.T, sub string, argv ...string) cli.Args {
	t.Helper()
	for _, c := range imageWatchCommand().Sub {
		if c.Name == sub {
			a, err := cli.ParseLeaf(c, argv)
			if err != nil {
				t.Fatalf("parse image-watch %s %v: %v", sub, argv, err)
			}
			return a
		}
	}
	t.Fatalf("unknown image-watch sub-verb %q", sub)
	return nil
}

type imageWatchServer struct {
	pollerState string
	checked     []string
	rollsQuery  string

	lungorRollsQuery string
}

func (s *imageWatchServer) start(t *testing.T) {
	t.Helper()
	checkedAt := time.Now().Add(-3 * time.Minute)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/projects/proj1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "proj1", "stack_id": "stack1"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/stacks/stack1/image-watches":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "w-web-111", "name": "skalpai-web", "service": "web", "node_space": "skalpai-production",
					"image_repo": "rg/skalpai/web", "enabled": true, "current_tag": "20261201-1000-aaa",
					"status": "idle", "last_checked_at": checkedAt},
				{"id": "w-core-222", "name": "skalpai-core", "service": "core", "node_space": "skalpai-production",
					"image_repo": "rg/skalpai/core", "enabled": true, "current_tag": "20261130-0900-bbb",
					"status": "held", "held_tag": "20261201-1100-ccc", "last_error": "rollout\nrolled back"},
				{"id": "w-lungor-333", "name": "lungor-core", "service": "core", "node_space": "lungor-production",
					"image_repo": "rg/lungor/core", "enabled": true, "current_tag": "20261202-1740-fff", "status": "failed"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/stacks/stack1/image-watches/w-lungor-333/rolls":
			s.lungorRollsQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"to_tag": "20261202-1740-fff", "result": "failed", "error_message": "rollout outcome not observed within 8m0s",
					"created_at": time.Now()},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/image-watch-poller/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": s.pollerState, "last_error": "registry 401"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/stacks/stack1/image-watches/w-core-222/rolls":
			s.rollsQuery = r.URL.RawQuery
			started := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
			finished := started.Add(95 * time.Second)
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"from_tag": "20261130-0900-bbb", "to_tag": "20261201-1100-ccc", "result": "rolled_back",
					"error_message": "soak failed", "log_tail": "panic: nil map\n", "created_at": started, "finished_at": finished},
				{"from_tag": "20261129-0800-ddd", "to_tag": "20261130-0900-bbb", "result": "live",
					"log_tail": "listening on :4100\n", "created_at": started.Add(-24 * time.Hour)},
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/check"):
			s.checked = append(s.checked, r.URL.Path)
			_ = json.NewEncoder(w).Encode(map[string]any{"found": true, "tag": "20261202-0800-eee"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	writeAPIConfig(t, srv.URL)
}

func TestImageWatchList_ResolvesStackFromProject(t *testing.T) {
	s := &imageWatchServer{pollerState: "running"}
	s.start(t)

	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	iio := &issueIO{Stdout: out, Stderr: errOut}
	if err := imageWatchList(context.Background(), iio, imageWatchArgs(t, "ls", "--project", "proj1")); err != nil {
		t.Fatalf("ls: %v", err)
	}
	got := out.String()
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 4 {
		t.Fatalf("want header + 3 rows, got:\n%s", got)
	}
	if !strings.HasPrefix(lines[1], "lungor-core") || !strings.HasPrefix(lines[2], "skalpai-core") {
		t.Errorf("rows must be sorted by name, got:\n%s", got)
	}
	for _, want := range []string{"held (held 20261201-1100-ccc)", "3m ago", "rollout rolled back", "20261201-1000-aaa",
		"last roll: rollout outcome not observed within 8m0s"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if errOut.Len() != 0 {
		t.Errorf("no warning expected while the poller runs, got %q", errOut.String())
	}
	if s.lungorRollsQuery != "limit=1" {
		t.Errorf("a failed watch with no last_error must fetch its latest roll only, query = %q", s.lungorRollsQuery)
	}
}

func TestImageWatchList_WarnsWhenPollerStopped(t *testing.T) {
	s := &imageWatchServer{pollerState: "failed"}
	s.start(t)

	errOut := &bytes.Buffer{}
	iio := &issueIO{Stdout: &bytes.Buffer{}, Stderr: errOut}
	if err := imageWatchList(context.Background(), iio, imageWatchArgs(t, "ls", "--stack", "stack1")); err != nil {
		t.Fatalf("ls: %v", err)
	}
	if !strings.Contains(errOut.String(), "poller is failed") || !strings.Contains(errOut.String(), "registry 401") {
		t.Errorf("expected a poller warning, got %q", errOut.String())
	}
}

func TestImageWatchList_RequiresProjectOrStack(t *testing.T) {
	s := &imageWatchServer{pollerState: "running"}
	s.start(t)

	iio := &issueIO{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	err := imageWatchList(context.Background(), iio, imageWatchArgs(t, "ls"))
	if err == nil || !strings.Contains(err.Error(), "--project or --stack") {
		t.Fatalf("want a project/stack error, got %v", err)
	}
}

func TestImageWatchRolls_ShowsLatestFailedLogOnly(t *testing.T) {
	s := &imageWatchServer{pollerState: "running"}
	s.start(t)

	out := &bytes.Buffer{}
	iio := &issueIO{Stdout: out, Stderr: &bytes.Buffer{}}
	if err := imageWatchRolls(context.Background(), iio, imageWatchArgs(t, "rolls", "--project", "proj1", "skalpai-core")); err != nil {
		t.Fatalf("rolls: %v", err)
	}
	got := out.String()
	if s.rollsQuery != "limit=10" {
		t.Errorf("rolls query = %q, want limit=10", s.rollsQuery)
	}
	for _, want := range []string{"rolled_back", "1m35s", "soak failed", "panic: nil map"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "listening on :4100") {
		t.Errorf("a live roll's log must stay hidden without --log:\n%s", got)
	}
}

func TestImageWatchRolls_LogFlagPrintsEveryTail(t *testing.T) {
	s := &imageWatchServer{pollerState: "running"}
	s.start(t)

	out := &bytes.Buffer{}
	iio := &issueIO{Stdout: out, Stderr: &bytes.Buffer{}}
	if err := imageWatchRolls(context.Background(), iio, imageWatchArgs(t, "rolls", "--project", "proj1", "--log", "--limit", "5", "w-core")); err != nil {
		t.Fatalf("rolls: %v", err)
	}
	if s.rollsQuery != "limit=5" {
		t.Errorf("rolls query = %q, want limit=5", s.rollsQuery)
	}
	if !strings.Contains(out.String(), "listening on :4100") {
		t.Errorf("--log must print every tail:\n%s", out.String())
	}
}

func TestImageWatchRolls_UnknownNameListsKnownOnes(t *testing.T) {
	s := &imageWatchServer{pollerState: "running"}
	s.start(t)

	iio := &issueIO{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}
	err := imageWatchRolls(context.Background(), iio, imageWatchArgs(t, "rolls", "--project", "proj1", "nope"))
	if err == nil || !strings.Contains(err.Error(), "skalpai-core, skalpai-web") {
		t.Fatalf("want the known names in the error, got %v", err)
	}
}

func TestImageWatchCheck_PostsOnTheWatchID(t *testing.T) {
	s := &imageWatchServer{pollerState: "running"}
	s.start(t)

	out := &bytes.Buffer{}
	iio := &issueIO{Stdout: out, Stderr: &bytes.Buffer{}}
	if err := imageWatchCheckNow(context.Background(), iio, imageWatchArgs(t, "check", "--project", "proj1", "skalpai-web")); err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(s.checked) != 1 || s.checked[0] != "/api/stacks/stack1/image-watches/w-web-111/check" {
		t.Fatalf("check calls = %v", s.checked)
	}
	if !strings.Contains(out.String(), "newest tag 20261202-0800-eee (running 20261201-1000-aaa)") {
		t.Errorf("unexpected output: %q", out.String())
	}
}
