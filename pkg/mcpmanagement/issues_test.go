// adr: 20261222120000
package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	issueFixtureID  = "11111111-1111-4111-8111-111111111111"
	issueFixtureReq = "019a0000-0000-7000-8000-000000000001"
	issueNewID      = "22222222-2222-4222-8222-222222222222"
	issueFirstID    = "33333333-3333-4333-8333-333333333333"
	issueBeforeID   = "44444444-4444-4444-8444-444444444444"
)

func issueBackend(t *testing.T, owner, previousScope, latestScope string, reads *atomic.Int32) *httptest.Server {
	t.Helper()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("issue read wrote state: %s %s", r.Method, r.URL.Path)
		}
		q := r.URL.Query()
		var out any
		switch r.URL.Path {
		case "/v1/apps/alpha":
			out = api.AppResponse{ID: "app-1", Slug: "alpha"}
		case "/v1/apps/alpha/issues":
			reads.Add(1)
			if q.Get("state") != "open" || q.Get("sort") != "impact" {
				t.Errorf("list filters = %v", q)
			}
			out = api.ListIssuesResponse{NextCursor: "more", Items: []api.Issue{{ID: "staging-issue", AppID: owner, Environment: "staging", Title: "staging-only"}, {ID: issueFixtureID, AppID: owner, Environment: "application", Impact24h: &api.IssueImpactSummary{UnattributedEvents: 3}, Title: "Boom " + testToken, AssigneeAccountID: "excluded-assignee", EventCount: 3}}}
		case "/v1/apps/alpha/issues/" + issueFixtureID:
			reads.Add(1)
			d := api.IssueDetail{Issue: api.Issue{ID: issueFixtureID, AppID: owner, Title: "Boom"}, Releases: []api.IssueRelease{{DeploymentID: issueFirstID, CommitSHA: "first-commit"}}}
			if q.Get("since") == "" {
				t.Error("issue read kept the 24-hour default window")
			}
			if q.Get("release_cursor") == "" {
				d.Releases, d.NextReleaseCursor = []api.IssueRelease{{DeploymentID: issueNewID}}, "older"
				d.Events = []api.IssueOccurrence{{DeploymentID: issueNewID, DebugRequestID: issueFixtureReq, VerifiedConsumerID: "excluded-customer",
					RuntimeLogs: &api.IssueRuntimeLogs{Status: api.IssueRuntimeLogsAttached, Lines: []api.IssueRuntimeLogLine{{Line: "last words"}}},
					IssueEvent:  api.IssueEvent{ExceptionType: "TypeError", Message: "bad " + testToken, Frames: []api.IssueFrame{{File: "handler.js", Line: 7, InApp: true}}}}}
			}
			out = d
		case "/v1/deployments/" + issueNewID:
			out = api.DeploymentResponse{ID: issueNewID, AppID: "app-1", Scope: latestScope}
		case "/v1/apps/alpha/deployments/" + issueFirstID + "/summary":
			out = api.DeploymentSummaryResponse{Deployment: api.DeploymentResponse{ID: issueFirstID, AppID: "app-1"},
				Previous: &api.DeploymentResponse{ID: issueBeforeID, AppID: "app-1", Scope: previousScope, CommitSHA: "before-commit"}}
		default:
			t.Errorf("unexpected read %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(b.Close)
	return b
}

func TestIssueToolsEvidenceAndConsent(t *testing.T) {
	for _, mode := range []string{"local", "approved", "denied", "replaced"} {
		t.Run(mode, func(t *testing.T) {
			var reads atomic.Int32
			b := issueBackend(t, "app-1", "", "", &reads)
			opts := Options{APIBase: b.URL}
			if mode != "local" {
				opts.Environments = &EnvironmentConsent{RequestReadApps: map[string]string{}}
				if mode == "approved" {
					opts.Environments.RequestReadApps["alpha"] = "app-1"
				} else if mode == "replaced" {
					opts.Environments.RequestReadApps["alpha"] = "old-app"
				}
			}
			denied := mode == "denied" || mode == "replaced"
			cs, ctx := connectConfiguredTestServer(t, b, opts, "2026-07-28")
			list := callTool(t, ctx, cs, listIssuesTool, listIssuesArgs{App: "alpha", Sort: "impact"}, denied)
			got := callTool(t, ctx, cs, getIssueTool, getIssueArgs{App: "alpha", IssueID: issueFixtureID}, denied)
			if denied {
				if reads.Load() != 0 {
					t.Fatal("issue evidence read without consent")
				}
				return
			}
			raw, _ := json.Marshal([]any{list, got})
			for _, bad := range []string{"excluded-", testToken} {
				if strings.Contains(string(raw), bad) {
					t.Errorf("leaked %q", bad)
				}
			}
			for _, want := range []string{`"next_arguments":{"app":"alpha","cursor":"more","sort":"impact"}`, "handler.js", "last words", "first-commit", "before-commit", releaseDiffTool, "gregale_get_request_evidence"} {
				if !strings.Contains(string(raw), want) {
					t.Errorf("evidence missing %q in %s", want, raw)
				}
			}
			if withheld := !strings.Contains(string(raw), "staging-only"); withheld != (mode == "approved") {
				t.Errorf("staging issue withheld=%v with %s access", withheld, mode)
			}
			if !strings.Contains(string(raw), `"unattributed_events_24h":3`) {
				t.Error("unattributed impact reads as zero customers")
			}
			var first struct {
				DeploymentID string `json:"deployment_id"`
			}
			if err := json.Unmarshal(got["first_release"], &first); err != nil || first.DeploymentID != issueFirstID {
				t.Errorf("first release = %s, want the oldest page's last row", got["first_release"])
			}
		})
	}
}

func TestIssueToolsRejectForeignAndMalformed(t *testing.T) {
	var reads atomic.Int32
	b := issueBackend(t, "app-2", "", "", &reads)
	cs, ctx := connectConfiguredTestServer(t, b, Options{APIBase: b.URL}, "2026-07-28")
	callTool(t, ctx, cs, getIssueTool, getIssueArgs{App: "alpha", IssueID: "../other"}, true)
	callTool(t, ctx, cs, listIssuesTool, listIssuesArgs{App: "alpha", State: "closed"}, true)
	if reads.Load() != 0 {
		t.Fatal("malformed arguments reached the API")
	}
	callTool(t, ctx, cs, getIssueTool, getIssueArgs{App: "alpha", IssueID: issueFixtureID}, true)
	callTool(t, ctx, cs, listIssuesTool, listIssuesArgs{App: "alpha", Sort: "impact"}, true)
}

func TestIssuePreviousReleaseStaysInEnvironment(t *testing.T) {
	var reads atomic.Int32
	b := issueBackend(t, "app-1", "staging", "", &reads)
	cs, ctx := connectConfiguredTestServer(t, b, Options{APIBase: b.URL}, "2026-07-28")
	got := callTool(t, ctx, cs, getIssueTool, getIssueArgs{App: "alpha", IssueID: issueFixtureID}, false)
	if got["previous_release"] != nil || !strings.Contains(string(got["omitted"]), "previous_release") {
		t.Fatalf("release from another environment offered as baseline: %s", got["previous_release"])
	}
}

// Crash logs and exception text of an environment need the same consent as
// that environment's logs.
func TestIssueNeedsEnvironmentConsent(t *testing.T) {
	var reads atomic.Int32
	b := issueBackend(t, "app-1", "", "staging", &reads)
	opts := Options{APIBase: b.URL, Environments: &EnvironmentConsent{RequestReadApps: map[string]string{"alpha": "app-1"}}}
	cs, ctx := connectConfiguredTestServer(t, b, opts, "2026-07-28")
	got := callTool(t, ctx, cs, getIssueTool, getIssueArgs{App: "alpha", IssueID: issueFixtureID}, true)
	if raw, _ := json.Marshal(got); string(got["code"]) != `"environment_access_denied"` || strings.Contains(string(raw), "last words") {
		t.Fatalf("staging issue readable without staging consent: %s", raw)
	}
}
