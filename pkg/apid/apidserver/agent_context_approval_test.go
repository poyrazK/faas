// adr: 20261218233807
package apidserver_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// An agent that chose no approvals still asks before a context package
// version goes live, by every way there is; its drafts and a person's own
// requests do not ask.
func TestHandlers_AgentAsksBeforeAContextVersionGoesLive(t *testing.T) {
	srv, store := apidserver.NewCliAuthTestServer(t)
	ctx := t.Context()
	acct, err := store.CreateAccount(ctx, "context-live@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	mint := func(label string, scopes ...string) string {
		t.Helper()
		plaintext, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateAPIKey(ctx, acct.ID, hash, label, scopes); err != nil {
			t.Fatal(err)
		}
		return plaintext
	}
	agent := mint("context-agent", api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite)
	person := mint("context-person", api.ScopeDeployWrite)
	asks := func(key, method, path string) bool {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/v1/agent-context-packages/shop"+path, strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+key)
		srv.ServeHTTP(rec, r)
		if rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden {
			t.Fatalf("%s %s = %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Code == http.StatusPreconditionRequired && strings.Contains(rec.Body.String(), api.CodeApprovalRequired)
	}
	for _, route := range [][2]string{{"POST", "/proposals/p1/promote"}, {"PUT", "/live"}, {"POST", "/rollback"}, {"PUT", "/canary"}, {"PUT", "/git"},
		{"POST", "/versions?live=true"}, {"POST", "/versions?live=1"}} {
		if !asks(agent, route[0], route[1]) {
			t.Errorf("an agent's %s %s did not ask a person", route[0], route[1])
		}
		if asks(person, route[0], route[1]) {
			t.Errorf("a person's %s %s asked for approval", route[0], route[1])
		}
	}
	for _, route := range [][2]string{{"POST", "/versions"}, {"POST", "/versions?live=false"}, {"POST", "/proposals"}, {"POST", "/suggestions/preview"}} {
		if asks(agent, route[0], route[1]) {
			t.Errorf("an agent's %s %s asked for approval", route[0], route[1])
		}
	}
}
