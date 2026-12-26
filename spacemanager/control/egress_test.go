//go:build linux

package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lalternativefabrique/sklp/space/egress"
)

func TestTheNodeAnswersEverySpaceFilter(t *testing.T) {
	t.Cleanup(func() { SetEgress(nil) })
	rec := httptest.NewRecorder()
	serveEgress(rec, httptest.NewRequest(http.MethodGet, RouteEgress, nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("without a source: %d", rec.Code)
	}

	SetEgress(func(context.Context) []SpaceEgress {
		return []SpaceEgress{
			{Space: "app", Report: &egress.Report{Allow: []string{"*.scw.cloud"}, Filtering: true, RulesetSHA256: "ab"}},
			{Space: "broken", Error: "worker dead"},
		}
	})
	rec = httptest.NewRecorder()
	serveEgress(rec, httptest.NewRequest(http.MethodGet, RouteEgress, nil))
	var res EgressResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(res.Spaces) != 2 || !res.Spaces[0].Report.Filtering || res.Spaces[1].Error == "" {
		t.Fatalf("answer %+v", res)
	}

	rec = httptest.NewRecorder()
	serveEgress(rec, httptest.NewRequest(http.MethodPost, RouteEgress, nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST answered %d", rec.Code)
	}
}
