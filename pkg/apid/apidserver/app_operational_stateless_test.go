package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func advisoryRow(t *testing.T, appID string, paths ...string) state.Event {
	t.Helper()
	events := make([]map[string]any, 0, len(paths))
	for _, p := range paths {
		events = append(events, map[string]any{"path": p, "mask": "create,modify", "pid": 7, "ts_unix_ms": 1})
	}
	data, err := json.Marshal(map[string]any{"instance": "i-1", "app_id": appID, "count": len(paths), "events": events, "severity": "high"})
	if err != nil {
		t.Fatal(err)
	}
	return state.Event{Kind: api.StatelessAdvisoryAuditKind, Data: data}
}

func TestAppStatelessRecommendation(t *testing.T) {
	tests := []struct {
		name      string
		rows      []state.Event
		found     bool
		message   []string
		notInText []string
	}{
		{name: "no rows", rows: nil},
		{name: "other kinds are ignored", rows: []state.Event{{Kind: "deploy.created", Data: json.RawMessage(`{"events":[{"path":"/data/x"}]}`)}}},
		{name: "undecodable row is skipped", rows: []state.Event{{Kind: api.StatelessAdvisoryAuditKind, Data: json.RawMessage(`not json`)}}},
		{
			name:    "one path",
			rows:    []state.Event{advisoryRow(t, "a", "/data/notes.txt")},
			found:   true,
			message: []string{"In the last 24 hours the app wrote to /data/notes.txt on its local disk.", "lost when the app parks or redeploys"},
		},
		{
			name:      "repeated paths are named once and the rest counted",
			rows:      []state.Event{advisoryRow(t, "a", "/data/a", "/data/b"), advisoryRow(t, "a", "/data/a", "/db/c", "/data/d", "/data/e")},
			found:     true,
			message:   []string{"/data/a, /data/b, /db/c and 2 more on its local disk"},
			notInText: []string{"/data/a, /data/b, /db/c, /data/a"},
		},
		{
			name:      "control characters in a guest path are dropped",
			rows:      []state.Event{advisoryRow(t, "a", "/data/evil\n\x1b[31mred")},
			found:     true,
			message:   []string{"/data/evil[31mred"},
			notInText: []string{"\n", "\x1b"},
		},
		{
			name:    "a long path is cut",
			rows:    []state.Event{advisoryRow(t, "a", "/data/"+strings.Repeat("x", 300))},
			found:   true,
			message: []string{"/data/" + strings.Repeat("x", 114) + "…"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, found := apidserver.AppStatelessRecommendation("notes", tc.rows)
			if found != tc.found {
				t.Fatalf("found = %t, want %t (%+v)", found, tc.found, got)
			}
			if !found {
				return
			}
			if got.Code != "local_disk_writes" || got.Severity != "warning" {
				t.Fatalf("code/severity = %s/%s", got.Code, got.Severity)
			}
			for _, want := range tc.message {
				if !strings.Contains(got.Message, want) {
					t.Errorf("message missing %q: %s", want, got.Message)
				}
			}
			for _, bad := range tc.notInText {
				if strings.Contains(got.Message, bad) {
					t.Errorf("message contains %q: %q", bad, got.Message)
				}
			}
			for _, want := range []string{
				"`gregale add postgres --app notes`, Hobby plan and up",
				"`gregale add bucket <name> --app notes`",
				"`gregale audit list --kind-prefix stateless.advisory --app notes --verbose`",
			} {
				if !strings.Contains(got.Next, want) {
					t.Errorf("next missing %q: %s", want, got.Next)
				}
			}
		})
	}
}

func TestAppOperationalSummaryReportsLocalDiskWrites(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.SeedAppForTimeline(t, e, "disk-writes")
	other := apidserver.SeedAppForTimeline(t, e, "disk-writes-other")
	summary := func() []api.AppOperationalRecommendation {
		t.Helper()
		rec := e.Do(t, http.MethodGet, "/v1/apps/"+app.Slug+"/operational-summary", nil, nil)
		var got api.AppOperationalSummary
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("summary: %d %s", rec.Code, rec.Body)
		}
		return got.Recommendations
	}
	hasLocalDiskWrites := func(recs []api.AppOperationalRecommendation) bool {
		for _, r := range recs {
			if r.Code == "local_disk_writes" {
				return true
			}
		}
		return false
	}
	if recs := summary(); hasLocalDiskWrites(recs) {
		t.Fatalf("recommendation without a write: %+v", recs)
	}
	subject := e.Acct().ID
	// Another app's write is not this app's.
	if err := (*e.Store()).AppendEvent(t.Context(), "vmmd", api.StatelessAdvisoryAuditKind, &subject, advisoryRow(t, other.ID, "/data/other.txt").Data); err != nil {
		t.Fatal(err)
	}
	if recs := summary(); hasLocalDiskWrites(recs) {
		t.Fatalf("another app's write reported: %+v", recs)
	}
	if err := (*e.Store()).AppendEvent(t.Context(), "vmmd", api.StatelessAdvisoryAuditKind, &subject, advisoryRow(t, app.ID, "/data/notes.txt").Data); err != nil {
		t.Fatal(err)
	}
	recs := summary()
	if len(recs) == 0 || recs[0].Code != "local_disk_writes" || recs[0].Severity != "warning" {
		t.Fatalf("local-disk recommendation missing or not first: %+v", recs)
	}
	if !strings.Contains(recs[0].Message, "/data/notes.txt") || strings.Contains(recs[0].Message, "other.txt") {
		t.Fatalf("message = %s", recs[0].Message)
	}
}
