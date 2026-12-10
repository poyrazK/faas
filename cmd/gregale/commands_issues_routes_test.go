package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// Issues prod hunt r118: an HTTP issue spans every route that returned its
// status, so `debug issue get` lists them with their counts.
func TestIssueGetListsHTTPIssueRoutes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/v1/apps/frontend/issues/i1" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(api.IssueDetail{
			Issue:  api.Issue{ID: "i1", Title: "HTTP 502 Bad Gateway from the app (a service it calls failed)", EventCount: 629},
			Events: []api.IssueOccurrence{{IssueEvent: api.IssueEvent{SourceKind: "http", ExceptionType: api.IssueUpstreamErrorClass, Route: "GET /", HTTPStatus: 502}}},
			Routes: []api.IssueRouteCount{{Route: "GET /", Events: 400}, {Route: "GET /api", Events: 229}},
		})
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	previousOut, previousJSON := (*main.OsStdout), (*main.JsonOutput)
	var out bytes.Buffer
	(*main.OsStdout), (*main.JsonOutput) = &out, false
	t.Cleanup(func() { (*main.OsStdout), (*main.JsonOutput) = previousOut, previousJSON })

	if code := main.CmdIssues([]string{"get", "i1", "--app", "frontend"}); code != 0 {
		t.Fatalf("get = %d: %s", code, out.String())
	}
	text := out.String()
	for _, want := range []string{"Routes:", "GET /", "400 events", "GET /api", "229 events"} {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
}
