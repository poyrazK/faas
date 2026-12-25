package capgate

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/productcap"
)

// adr: 20261218143724 — missions, the directory, cross-account work, A2A and
// customer connections are parts of hosted agents: their own flags name agents
// as their parent, so their routes belong to it too.
func TestAgentRoutesBelongToAgents(t *testing.T) {
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	g := New(catalog, nil)
	for path, want := range map[string]string{
		"/v1/agent-missions/{id}/events":       "agents",
		"/v1/agent-directory/{app}":            "agents",
		"/v1/agent-listings/{id}/revoke":       "agents",
		"/v1/agent-listing-offers/{id}/accept": "agents",
		"/v1/orgs/{slug}/agent-allowances":     "agents",
		"/v1/orgs/{slug}/agent-remotes":        "agents",
		"/v1/orgs/{slug}/agent-approvals":      "agents",
		"/v1/a2a/agents/{slug}/{rest...}":      "agents",
		"/v1/tenant-connections/{id}":          "agents",
		"/v1/oauth-clients":                    "agents",
		"/oauth/connect":                       "agents",
		"/oauth/connections/callback":          "agents",
		"/v1/docs/feedback":                    "docs-and-trust",
		// Neighbours that keep their own owner.
		"/v1/agent-approvals":               "api-keys",
		"/v1/orgs/{slug}/agent-connections": "api-keys",
		"/v1/agent-offers":                  "agent-offers",
	} {
		if got := g.owner(path); got != want {
			t.Errorf("%s belongs to %q, want %q", path, got, want)
		}
	}
	// Turning capture off is never a feature to release.
	if _, ok := g.SettingCapability("app.issue_capture=off"); ok {
		t.Error("issue_capture=off is gated")
	}
	if got, _ := g.SettingCapability("app.issue_capture=auto"); got != "issues" {
		t.Errorf("issue_capture=auto belongs to %q, want issues", got)
	}
}
