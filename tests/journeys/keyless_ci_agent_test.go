package journeys

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestKeylessCIAgent covers keyless CI agent connections
// (ADR-20261211105719) black-box: an agent key connection trusts one GitHub
// Actions workflow and branch, only an admin sets that, only an agent key
// takes it, and the exchange mints nothing for a token it cannot verify. A
// real run token needs a GitHub Actions run, which this suite is not.
func TestKeylessCIAgent(t *testing.T) {
	tg := needs(t, tierFull, true)
	top := t
	s := newStory(t)
	var agentKey, agentID, adminKey, deployID string
	trust := map[string]any{"repository": "gregale-e2e/keyless-ci", "repository_id": 1, "repository_owner_id": 2, "branch": "main"}

	s.step("keys", func(t *testing.T) {
		agentKey, agentID = tg.scopedKeyWithID(t, top, "keyless-ci", "agent", "deploy:write")
		adminKey, _ = tg.scopedKeyWithID(t, top, "keyless-ci-admin", "admin")
		_, deployID = tg.scopedKeyWithID(t, top, "keyless-ci-deploy", "deploy:write")
	})
	s.step("trust_the_workflow", func(t *testing.T) {
		r := tg.apiCall(http.MethodPut, "/v1/agent-connections/"+agentID+"/github-actions", trust, adminKey)
		if r.status == http.StatusNotFound && !strings.Contains(string(r.body), "agent connection") {
			t.Skipf("this Gregale has no keyless CI connections yet: %s", r)
		}
		if r.err != nil || r.status != http.StatusOK {
			t.Fatalf("PUT github-actions: %s", r)
		}
		var resp struct {
			ConnectionID string `json:"connection_id"`
			WorkflowPath string `json:"workflow_path"`
			Ref          string `json:"ref"`
			Audience     string `json:"audience"`
		}
		if err := json.Unmarshal(r.body, &resp); err != nil || resp.ConnectionID != agentID ||
			resp.WorkflowPath != ".github/workflows/gregale-agent.yml" || resp.Ref != "refs/heads/main" || resp.Audience != "gregale" {
			t.Fatalf("trust = %+v (%v): %s", resp, err, r.body)
		}
	})
	s.check("only_an_admin_sets_it", func(t *testing.T) {
		if r := tg.apiCall(http.MethodPut, "/v1/agent-connections/"+agentID+"/github-actions", trust, agentKey); r.status != http.StatusForbidden {
			t.Fatalf("the agent trusting a workflow for itself: %s", r)
		}
	})
	s.check("only_an_agent_key_takes_it", func(t *testing.T) {
		if r := tg.apiCall(http.MethodPut, "/v1/agent-connections/"+deployID+"/github-actions", trust, adminKey); r.status != http.StatusNotFound {
			t.Fatalf("a deploy key: %s", r)
		}
	})
	s.check("malformed_branch_refused", func(t *testing.T) {
		bad := map[string]any{"repository": "gregale-e2e/keyless-ci", "repository_id": 1, "repository_owner_id": 2, "branch": "a..b"}
		if r := tg.apiCall(http.MethodPut, "/v1/agent-connections/"+agentID+"/github-actions", bad, adminKey); r.status != http.StatusBadRequest {
			t.Fatalf("a malformed branch: %s", r)
		}
	})
	s.check("exchange_mints_nothing_unverified", func(t *testing.T) {
		body := map[string]any{"provider": "github", "aud": "gregale", "capability": "agent", "connection": agentID,
			"token": unsignedGitHubToken("repo:gregale-e2e/keyless-ci:ref:refs/heads/main")}
		r := tg.apiCall(http.MethodPost, "/v1/auth/oidc/exchange", body, "")
		if r.status != http.StatusUnauthorized || strings.Contains(string(r.body), "fp_run_") {
			t.Fatalf("an unsigned token: %s", r)
		}
	})
	s.check("run_scopes_need_agent_capability", func(t *testing.T) {
		body := map[string]any{"provider": "github", "aud": "gregale", "scopes": []string{"sandboxes:write"},
			"token": unsignedGitHubToken("repo:gregale-e2e/keyless-ci:ref:refs/heads/main")}
		if r := tg.apiCall(http.MethodPost, "/v1/auth/oidc/exchange", body, ""); r.status != http.StatusBadRequest {
			t.Fatalf("scopes on a deploy exchange: %s", r)
		}
	})
	// Amendment 2: activity filters by a GitHub Actions run ID. A real run
	// token needs an Actions run, so this checks the filter's contract only.
	s.check("activity_filters_by_run", func(t *testing.T) {
		r := tg.apiCall(http.MethodGet, "/v1/agent-connections/"+agentID+"/activity?run=1", nil, adminKey)
		var page struct {
			Activity []json.RawMessage `json:"activity"`
		}
		if r.status != http.StatusOK || json.Unmarshal(r.body, &page) != nil || page.Activity == nil || len(page.Activity) != 0 {
			t.Fatalf("activity of a run that never ran: %s", r)
		}
		if r := tg.apiCall(http.MethodGet, "/v1/agent-connections/"+agentID+"/activity?run=abc", nil, adminKey); r.status != http.StatusBadRequest {
			t.Fatalf("a run that is not a run ID: %s", r)
		}
	})
	s.check("revoked_connection_takes_no_trust", func(t *testing.T) {
		tg.ok(t, time.Minute, "key", "delete", agentID)
		if r := tg.apiCall(http.MethodPut, "/v1/agent-connections/"+agentID+"/github-actions", trust, adminKey); r.status != http.StatusNotFound {
			t.Fatalf("a revoked connection: %s", r)
		}
	})
}

// unsignedGitHubToken is a JWT envelope with GitHub Actions' issuer and a
// signature no key verifies.
func unsignedGitHubToken(subject string) string {
	enc := base64.RawURLEncoding.EncodeToString
	payload := `{"iss":"https://token.actions.githubusercontent.com","sub":"` + subject + `","aud":"gregale","exp":` +
		strconv.FormatInt(time.Now().Add(5*time.Minute).Unix(), 10) + `}`
	return enc([]byte(`{"alg":"RS256","kid":"e2e"}`)) + "." + enc([]byte(payload)) + "." + enc([]byte("not-a-signature"))
}
