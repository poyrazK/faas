package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// Exercise browser consent and real hosted MCP discovery separately from the
// API integration suite, which builds and probes a local FastAPI fixture.
func TestFirstGitPreviewFreshOAuthDiscovery(t *testing.T) {
	f := newRemoteFixtureWithOptions(t, true, HTTPOptions{Hosted: true, Onboarding: "browser"})
	const repo = "https://github.com/acme/api"
	f.mu.Lock()
	f.apiHook = func(w http.ResponseWriter, r *http.Request, account string) bool {
		if r.URL.Path != "/v1/first-git-previews" {
			return false
		}
		if r.Method != http.MethodGet || account != "alice" {
			t.Error("unexpected discovery request")
		}
		row := api.FirstGitPreview{OperationID: "review", RepositoryURL: repo, CommitSHA: strings.Repeat("a", 40), Visibility: api.AppVisibilityInternal}
		pr := row
		pr.RepositoryURL, pr.PullRequest, pr.OperationID = "", repo+"/pull/42", "other"
		_ = json.NewEncoder(w).Encode(api.FirstGitPreviewList{Items: []api.FirstGitPreview{pr, row}})
		return true
	}
	f.mu.Unlock()
	for _, limited := range []bool{false, true} {
		flow := f.begin(scopeRead + " " + scopeWrite)
		start := f.submitConsent(flow, url.Values{"request_id": {flow.requestID}, "csrf": {flow.csrf}, "decision": {"start-login"}, "toolsets": {"core"}}, f.server.URL)
		_ = start.Body.Close()
		if start.StatusCode != http.StatusSeeOther {
			t.Fatalf("hosted login %d", start.StatusCode)
		}
		var apps []string
		if limited {
			apps = []string{"alpha"}
		}
		csrf := browserReviewCSRF(t, f, flow)
		allowed := f.consent(flow, "approve", "", f.server.URL, csrf, true, apps...)
		_ = allowed.Body.Close()
		callback, err := url.Parse(allowed.Header.Get("Location"))
		if err != nil || allowed.StatusCode != http.StatusSeeOther || callback.Query().Get("code") == "" {
			t.Fatalf("hosted consent %d", allowed.StatusCode)
		}
		var tokens tokenResponse
		decodeResponse(t, f.exchange(callback.Query().Get("code"), testVerifier, f.resource, f.clientID), &tokens) //nolint:bodyclose // decodeResponse closes the response body.
		for range 2 {
			cs, ctx := f.connect(tokens, "2026-07-28")
			tools := listedTools(t, ctx, cs)
			for _, name := range []string{listFirstGitPreviewsTool, planFirstGitPreviewTool, continueFirstGitPreviewTool} {
				if tools[name] == limited {
					t.Fatalf("tool %s, scoped=%v", name, limited)
				}
			}
			if !limited {
				data := callTool(t, ctx, cs, listFirstGitPreviewsTool, map[string]any{"source": repo}, false)
				var rows []api.FirstGitPreview
				if json.Unmarshal(data["items"], &rows) != nil || len(rows) != 1 || rows[0].OperationID != "review" {
					t.Fatal("did not recover the default branch review")
				}
			}
			_ = cs.Close()
		}
	}
}
