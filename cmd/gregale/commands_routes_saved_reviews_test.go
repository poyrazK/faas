package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestRouteSavedReviewsCLI(t *testing.T) {
	const candidate = "22222222-2222-4222-8222-222222222222"
	const baseline = "11111111-1111-4111-8111-111111111111"
	const environmentID = "33333333-3333-4333-8333-333333333333"
	from := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	first := api.RouteReleaseReviewSnapshot{
		EvidenceSHA256: strings.Repeat("a", 64),
		SavedAt:        from.Add(time.Hour),
		Evidence: api.RouteReleaseReviewEvidence{
			Version: 1, AppID: "app-id", Scope: "staging", EnvironmentID: environmentID,
			CandidateDeployment: candidate, BaselineDeployment: baseline,
			From: from, Until: from.Add(5 * time.Minute),
			Routes: []api.RouteReleaseReviewRow{
				{Method: "GET", Path: "/health", Verdict: api.RouteReleaseVerdict{Status: "within_policy"}},
				{Method: "GET", Path: "/checkout", Verdict: api.RouteReleaseVerdict{Status: "regressed", Reason: "candidate_exceeds_budget_and_worsened"}},
				{Method: "GET", Path: "/sparse", Verdict: api.RouteReleaseVerdict{Status: "unknown", Reason: "insufficient_requests"}},
			},
		},
	}
	second := first
	second.EvidenceSHA256 = strings.Repeat("b", 64)
	second.SavedAt = first.SavedAt.Add(-time.Minute)
	for _, tt := range []struct {
		name, verb  string
		flags       []string
		wantCursors []string
		wantDigest  string
		want        any
		wantText    []string
		wrongDigest bool
		wrongScope  bool
		defaultLane bool
		archived    bool
		wantExit    int
		wantErr     string
	}{
		{name: "list renders verdict counts and cursor", verb: "list", wantCursors: []string{""},
			wantText: []string{baseline, candidate, "1 within policy, 1 regressed, 1 unknown", "--before " + first.EvidenceSHA256}},
		{name: "list returns the selected page", verb: "list", flags: []string{"--before", first.EvidenceSHA256, "--json"},
			wantCursors: []string{first.EvidenceSHA256}, want: api.RouteReleaseReviewSnapshotPage{Items: []api.RouteReleaseReviewSnapshot{second}}},
		{name: "show opens an older digest in one request", verb: "show", flags: []string{"--digest", second.EvidenceSHA256, "--json"},
			wantCursors: []string{""}, wantDigest: second.EvidenceSHA256, want: second},
		{name: "show opens an archived digest by environment ID", verb: "show", archived: true, flags: []string{"--digest", second.EvidenceSHA256, "--json"},
			wantCursors: []string{""}, wantDigest: second.EvidenceSHA256, want: second},
		{name: "show rejects a different archived environment", verb: "show", archived: true, flags: []string{"--digest", second.EvidenceSHA256},
			wantCursors: []string{""}, wantDigest: second.EvidenceSHA256, wrongScope: true, wantExit: 1, wantErr: "selected release and scope"},
		{name: "show rejects mixing archive and slug selectors", verb: "show", archived: true, flags: []string{"--environment", "staging", "--digest", second.EvidenceSHA256},
			wantExit: 1, wantErr: "Invalid route review scope"},
		{name: "show renders a saved verdict without gating", verb: "show", flags: []string{"--digest", first.EvidenceSHA256},
			wantCursors: []string{""}, wantDigest: first.EvidenceSHA256, wantText: []string{"GET /checkout", "Regressed", "insufficient requests", first.EvidenceSHA256}},
		{name: "show fails when the digest is absent", verb: "show", flags: []string{"--digest", strings.Repeat("f", 64)},
			wantCursors: []string{""}, wantDigest: strings.Repeat("f", 64), wantExit: 1, wantErr: "Saved route review not found"},
		{name: "show rejects a different digest", verb: "show", flags: []string{"--digest", second.EvidenceSHA256},
			wantCursors: []string{""}, wantDigest: second.EvidenceSHA256, wrongDigest: true, wantExit: 1, wantErr: "requested saved route review digest"},
		{name: "show rejects a different scope", verb: "show", flags: []string{"--digest", second.EvidenceSHA256},
			wantCursors: []string{""}, wantDigest: second.EvidenceSHA256, wrongScope: true, wantExit: 1, wantErr: "selected release and scope"},
		{name: "empty default lane has a JSON page", verb: "list", flags: []string{"--json"},
			wantCursors: []string{""}, defaultLane: true, want: api.RouteReleaseReviewSnapshotPage{Items: []api.RouteReleaseReviewSnapshot{}}},
		{name: "show requires a complete digest", verb: "show", flags: []string{"--digest", "abc"},
			wantExit: 1, wantErr: "Invalid review digest"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				call := int(calls.Add(1)) - 1
				query := r.URL.Query()
				if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/demo/deployments/"+candidate+"/route-reviews" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
				}
				if call >= len(tt.wantCursors) || query.Get("before") != tt.wantCursors[call] {
					t.Errorf("unexpected cursor at request %d: %s", call+1, r.URL)
				}
				if query.Get("evidence_sha256") != tt.wantDigest || (tt.wantDigest != "" && query.Has("before")) {
					t.Errorf("unexpected digest or cursor at request %d: %s", call+1, r.URL)
				}
				if tt.defaultLane {
					if query.Get("scope") != "default" || query.Has("environment") {
						t.Errorf("request did not use the default lane: %s", r.URL)
					}
					main.WriteJSONTest(w, api.RouteReleaseReviewSnapshotPage{Items: []api.RouteReleaseReviewSnapshot{}})
					return
				}
				if tt.archived {
					if query.Get("environment_id") != environmentID || query.Has("environment") || query.Has("scope") {
						t.Errorf("request did not use the archived environment ID: %s", r.URL)
					}
				} else if query.Get("environment") != "staging" || query.Has("scope") || query.Has("environment_id") {
					t.Errorf("request did not use staging: %s", r.URL)
				}
				if tt.wantDigest != "" {
					page := api.RouteReleaseReviewSnapshotPage{Items: []api.RouteReleaseReviewSnapshot{}}
					switch tt.wantDigest {
					case first.EvidenceSHA256:
						page.Items = append(page.Items, first)
					case second.EvidenceSHA256:
						snapshot := second
						if tt.wrongDigest {
							snapshot.EvidenceSHA256 = first.EvidenceSHA256
						}
						if tt.wrongScope {
							snapshot.Evidence.Scope = "production"
							snapshot.Evidence.EnvironmentID = baseline
						}
						page.Items = append(page.Items, snapshot)
					}
					main.WriteJSONTest(w, page)
					return
				}
				page := api.RouteReleaseReviewSnapshotPage{Items: []api.RouteReleaseReviewSnapshot{first}, NextBefore: first.EvidenceSHA256}
				if query.Has("before") {
					page = api.RouteReleaseReviewSnapshotPage{Items: []api.RouteReleaseReviewSnapshot{second}}
				}
				main.WriteJSONTest(w, page)
			}))
			defer server.Close()
			main.SetPreviewTestAuth(t)
			t.Setenv("GREGALE_API_URL", server.URL)
			t.Setenv("GREGALE_TOKEN", "test-token")
			var out, errOut bytes.Buffer
			oldOut, oldErr := *main.OsStdout, *main.OsStderr
			*main.OsStdout, *main.OsStderr = &out, &errOut
			t.Cleanup(func() { *main.OsStdout, *main.OsStderr = oldOut, oldErr })
			main.ResetJSONOut(t)
			args := []string{"api", "route", "reviews", tt.verb, "demo", "--candidate", candidate}
			if tt.archived {
				args = append(args, "--environment-id", environmentID)
			} else if tt.defaultLane {
				args = append(args, "--scope", "default")
			} else {
				args = append(args, "--environment", "staging")
			}
			if got := main.Run(append(args, tt.flags...)); got != tt.wantExit {
				t.Fatalf("exit %d, want %d\n%s\n%s", got, tt.wantExit, &out, &errOut)
			}
			if got := int(calls.Load()); got != len(tt.wantCursors) {
				t.Fatalf("made %d API calls, want %d", got, len(tt.wantCursors))
			}
			if tt.wantErr != "" && (!strings.Contains(errOut.String(), tt.wantErr) || out.Len() != 0) {
				t.Fatalf("expected %q and no report, stdout = %q, stderr = %q", tt.wantErr, out.String(), errOut.String())
			}
			for _, part := range tt.wantText {
				if !strings.Contains(out.String(), part) {
					t.Errorf("report missing %q\n%s", part, &out)
				}
			}
			if tt.want != nil {
				want, err := json.Marshal(tt.want)
				if err != nil {
					t.Fatal(err)
				}
				var actual bytes.Buffer
				if err := json.Compact(&actual, out.Bytes()); err != nil || !slices.Equal(actual.Bytes(), want) {
					t.Fatalf("JSON mismatch: %v\ngot  %s\nwant %s", err, &out, want)
				}
			}
		})
	}
}
