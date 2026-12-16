package agentconnections_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
)

// adr: 20261211105719 — only a usable agent key connection takes a GitHub
// Actions trust, and the request is held to GitHub's shapes.
func TestSetGitHubActions(t *testing.T) {
	f := newFixture(t)
	agent := f.key("ci-acme-api", []string{api.ScopeAgent, api.ScopeDeployWrite}, time.Hour)
	plain := f.key("deploys", []string{api.ScopeDeployWrite}, time.Hour)
	expired := f.key("ci-old", []string{api.ScopeAgent}, -time.Minute)
	login := f.key(api.MCPLoginKeyLabel, []string{api.ScopeAgent, api.ScopeAppsRead}, time.Hour)
	h := agentconnections.SetGitHubActions(f.deps)
	body := `{"repository":"acme/api","repository_id":101,"repository_owner_id":202,"branch":"refs/heads/main"}`

	w := f.call(h, http.MethodPut, "/v1/agent-connections/"+agent.ID, nil, body)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	var resp api.AgentGitHubActionsTrustResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ConnectionID != agent.ID || resp.Ref != "refs/heads/main" || resp.WorkflowPath != api.AgentGitHubActionsWorkflowPath || resp.Audience != "gregale" {
		t.Fatalf("response = %+v", resp)
	}
	if trust, err := f.store.AgentGitHubActionsTrust(context.Background(), agent.ID); err != nil || trust.RepositoryOwnerID != 202 {
		t.Fatalf("stored trust = %+v, %v", trust, err)
	}
	if !slices.Contains(f.audits, "agent_connection.github_actions_trusted") {
		t.Fatalf("audits = %v", f.audits)
	}

	cases := []struct {
		name, id, body string
		status         int
	}{
		{"not an agent key", plain.ID, body, http.StatusNotFound},
		{"expired agent key", expired.ID, body, http.StatusNotFound},
		{"hosted MCP sign-in", login.ID, body, http.StatusNotFound},
		{"unknown key", "00000000-0000-0000-0000-000000000000", body, http.StatusNotFound},
		{"bad repository", agent.ID, `{"repository":"acme","repository_id":1,"repository_owner_id":1,"branch":"main"}`, http.StatusBadRequest},
		{"no repository ids", agent.ID, `{"repository":"acme/api","branch":"main"}`, http.StatusBadRequest},
		{"workflow outside .github/workflows", agent.ID, `{"repository":"acme/api","repository_id":1,"repository_owner_id":1,"workflow_path":"ci.yml","branch":"main"}`, http.StatusBadRequest},
		{"bad branch", agent.ID, `{"repository":"acme/api","repository_id":1,"repository_owner_id":1,"branch":"a..b"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if w := f.call(h, http.MethodPut, "/v1/agent-connections/"+tc.id, nil, tc.body); w.Code != tc.status {
				t.Fatalf("status %d (want %d): %s", w.Code, tc.status, w.Body)
			}
		})
	}
}
