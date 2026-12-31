// adr: 20261231093237 — mcp is admitted behind its switch, for a caller that
// could create an agent on the same servers, within the plan.
package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const mcpIntegration = "12345678-4444-4444-4444-444444444444"

func mcpBody(server string) string {
	return `{"preset":"codex","mcp":{"servers":[` + server + `]}}`
}

func TestSandboxMCPAdmission(t *testing.T) {
	server := func(name, path, tools string) string {
		return `{"name":"` + name + `","integration":"` + mcpIntegration + `","path":"` + path + `","tools":[` + tools + `]}`
	}
	good := server("billing", "/mcp", `"lookup"`)
	key := func(scopes ...string) *state.APIKey { return &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: scopes} }
	full := key(api.ScopeAppsRead, api.ScopeDeployWrite)
	for _, tc := range []struct {
		name, body string
		key        *state.APIKey
		off        bool
		status     int
		code       string
	}{
		{name: "a key that can create agents", body: mcpBody(good), key: full, status: http.StatusCreated},
		{name: "signed in", body: mcpBody(good), status: http.StatusCreated},
		{name: "off", body: mcpBody(good), key: full, off: true, status: http.StatusUnprocessableEntity, code: api.CodeSandboxMCPDisabled},
		{name: "a sandboxes key", body: mcpBody(good), key: key(api.ScopeAppsRead, api.ScopeSandboxesWrite), status: http.StatusForbidden},
		{name: "no app read", body: mcpBody(good), key: key(api.ScopeDeployWrite), status: http.StatusForbidden},
		{name: "a tenant's key", body: mcpBody(good), key: &state.APIKey{ID: sandboxCLIAccountKeyID, PlatformTenantID: "t", Scopes: []string{api.ScopeAdmin}}, status: http.StatusForbidden},
		{name: "no servers", body: mcpBody(""), key: full, status: http.StatusBadRequest},
		{name: "no tools", body: mcpBody(server("billing", "/mcp", "")), key: full, status: http.StatusBadRequest},
		{name: "bad name", body: mcpBody(server("Billing", "/mcp", `"lookup"`)), key: full, status: http.StatusBadRequest},
		{name: "bad path", body: mcpBody(server("billing", "/a/../mcp", `"lookup"`)), key: full, status: http.StatusBadRequest},
		{name: "a query in the path", body: mcpBody(server("billing", "/mcp?x=1", `"lookup"`)), key: full, status: http.StatusBadRequest},
		{name: "bad tool", body: mcpBody(server("billing", "/mcp", `"a b"`)), key: full, status: http.StatusBadRequest},
		{name: "a tool twice", body: mcpBody(server("billing", "/mcp", `"a","a"`)), key: full, status: http.StatusBadRequest},
		{name: "a server twice", body: mcpBody(good + "," + good), key: full, status: http.StatusBadRequest},
		{name: "its own url", body: strings.Replace(mcpBody(good), `"mcp":{`, `"mcp":{"url":"http://x",`, 1), key: full, status: http.StatusBadRequest},
		{name: "over the plan", body: strings.Replace(mcpBody(good), `"mcp":{`, `"mcp":{"calls_per_day":1000000,`, 1), key: full, status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.h.MCP = !tc.off
			status, problem, _ := f.createAs(tc.key, tc.body)
			if status != tc.status || tc.code != "" && problem.Code != tc.code {
				t.Fatalf("got %d %+v", status, problem)
			}
			if status != http.StatusCreated {
				if len(f.store.sessions) != 0 {
					t.Fatal("a refused session was stored")
				}
				return
			}
			a := f.store.admitted
			if a.MCP == nil || a.MCP.Servers[0].Integration != mcpIntegration || tc.key != nil && a.CLIAppIssuerKeyID != tc.key.ID || tc.key == nil && a.CLIAppIssuerKeyID != "" {
				t.Fatalf("admitted %+v by %q", a.MCP, a.CLIAppIssuerKeyID)
			}
			f.store.sessions[0].MCP = a.MCP
			var sb api.Sandbox
			f.call(t, f.h.Get, pro(), http.MethodGet, "", "", f.store.sessions[0].ID, &sb)
			if sb.MCP == nil || sb.MCP.URL != "http://127.0.0.1:2774/mcp" || len(sb.MCP.Servers) != 1 {
				t.Fatalf("view = %+v", sb.MCP)
			}
		})
	}
	f := newFixture(t)
	f.h.MCP = true
	f.store.err = &agentstore.SandboxMCPIntegrationError{Server: "billing", Integration: mcpIntegration}
	if status, problem, _ := f.createAs(full, mcpBody(good)); status != http.StatusNotFound || problem.Code != api.CodeSandboxMCPIntegrationNotFound {
		t.Errorf("an unusable integration: %d %+v", status, problem)
	}
}

// A key that GET by ID refuses reads nothing of the session's grants from the
// list by name either.
func TestSandboxListByNameHidesGrants(t *testing.T) {
	f := newFixture(t)
	f.h.MCP = true
	server := `{"name":"billing","integration":"` + mcpIntegration + `","path":"/mcp","tools":["lookup"]}`
	full := &state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeAppsRead, api.ScopeDeployWrite}}
	if status, problem, _ := f.createAs(full, strings.Replace(mcpBody(server), "{", `{"name":"reviewer",`, 1)); status != http.StatusCreated {
		t.Fatalf("create: %d %+v", status, problem)
	}
	f.store.sessions[0].RequiresAppRead = true
	f.store.sessions[0].MCP = &api.SandboxMCP{Servers: []api.SandboxMCPServer{{Name: "billing", Integration: mcpIntegration, Path: "/mcp", Tools: []string{"lookup"}}}}
	f.store.sessions[0].Private = &api.SandboxPrivate{Apps: []api.SandboxPrivateApp{{App: "billing", Environment: "default"}}}
	list := func(key *state.APIKey) api.Sandbox {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/sandboxes?name=reviewer", nil)
		w := httptest.NewRecorder()
		f.h.List(w, r.WithContext(middleware.WithPrincipal(r.Context(), pro(), key, nil)), pro())
		var out api.SandboxList
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || len(out.Items) != 1 {
			t.Fatalf("list: %d %s", w.Code, w.Body)
		}
		return out.Items[0]
	}
	if got := list(full); got.MCP == nil || got.Private == nil {
		t.Errorf("a key that may read apps sees mcp %+v, private %+v", got.MCP, got.Private)
	}
	if got := list(&state.APIKey{ID: sandboxCLIAccountKeyID, Scopes: []string{api.ScopeSandboxesRead}}); got.MCP != nil || got.Private != nil {
		t.Errorf("a sandboxes key sees mcp %+v, private %+v", got.MCP, got.Private)
	}
}
