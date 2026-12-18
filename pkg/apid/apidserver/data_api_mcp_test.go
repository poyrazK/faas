package apidserver_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// The MCP data routes (ADR-20261129150000) need an account credential and an
// app in that account before they reach the key store; pkg/apid/dataapimcp
// covers the store, sealing and the Data API calls.
func TestDataAPIMCPRoutesRequireAnAccountApp(t *testing.T) {
	env := apidserver.NewSourceRefTestServer(t, api.PlanPro, "mcp-api", 9003)
	serve := func(method, path, authorization string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(`{"operation":"select","relation":"notes"}`))
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		w := httptest.NewRecorder()
		(*env.H()).ServeHTTP(w, r)
		return w
	}
	routes := [][2]string{
		{http.MethodGet, "/v1/apps/%s/data-api/mcp"},
		{http.MethodPut, "/v1/apps/%s/data-api/mcp"},
		{http.MethodDelete, "/v1/apps/%s/data-api/mcp"},
		{http.MethodPost, "/v1/apps/%s/data-api/mcp/read"},
		{http.MethodPost, "/v1/apps/%s/data-api/mcp/write"},
		{http.MethodPost, "/v1/apps/%s/data-api/mcp/delete"},
	}
	for _, route := range routes {
		if w := serve(route[0], strings.Replace(route[1], "%s", "mcp-api", 1), ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d", route[0], route[1], w.Code)
		}
		if w := serve(route[0], strings.Replace(route[1], "%s", "not-mine", 1), "Bearer "+*env.Key()); w.Code != http.StatusNotFound {
			t.Fatalf("unknown app %s %s = %d %s", route[0], route[1], w.Code, w.Body)
		}
	}
	// The test server wires no key store, so the owner route answers that
	// the tools are unavailable rather than pretending they are off.
	w := serve(http.MethodGet, "/v1/apps/mcp-api/data-api/mcp", "Bearer "+*env.Key())
	if w.Code != http.StatusServiceUnavailable && !(w.Code == http.StatusOK && strings.Contains(w.Body.String(), `"enabled":false`)) {
		t.Fatalf("settings = %d %s", w.Code, w.Body)
	}
}

// Writes and deletes return the rows they change, so an API key needs
// data:read as well as deploy:write (ADR-20261129150000 amendment 1).
func TestDataAPIMCPWriteRoutesNeedDataRead(t *testing.T) {
	env := apidserver.NewSourceRefTestServer(t, api.PlanPro, "mcp-api", 9004)
	key := func(scopes ...string) string {
		plain, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := (*env.Store()).CreateAPIKey(t.Context(), *env.AcctID(), hash, "mcp-"+strings.Join(scopes, "-"), scopes); err != nil {
			t.Fatal(err)
		}
		return plain
	}
	deployOnly, both := key(api.ScopeDeployWrite), key(api.ScopeDeployWrite, api.ScopeDataRead)
	for _, route := range []string{"write", "delete"} {
		serve := func(plain string) *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "/v1/apps/mcp-api/data-api/mcp/"+route, strings.NewReader(`{"operation":"insert","relation":"notes","body":{}}`))
			r.Header.Set("Authorization", "Bearer "+plain)
			w := httptest.NewRecorder()
			(*env.H()).ServeHTTP(w, r)
			return w
		}
		if w := serve(deployOnly); w.Code != http.StatusForbidden {
			t.Fatalf("deploy:write without data:read on %s = %d %s, want 403", route, w.Code, w.Body)
		}
		if w := serve(both); w.Code == http.StatusForbidden || w.Code == http.StatusUnauthorized {
			t.Fatalf("deploy:write with data:read on %s = %d %s", route, w.Code, w.Body)
		}
	}
}

// The routes that read and change customer rows need MFA like the settings
// routes; API keys and agent keys are not MFA-bound and pass.
func TestDataAPIMCPRequestRoutesRequireMFA(t *testing.T) {
	e := apidserver.SetupWithMFA(t, api.PlanPro, false, true)
	for _, route := range []string{"read", "write", "delete"} {
		r := httptest.NewRequest(http.MethodPost, "/v1/apps/mcp-api/data-api/mcp/"+route, strings.NewReader(`{"operation":"select","relation":"notes"}`))
		r.AddCookie(e.MfaIssueWithPending(t, true))
		w := httptest.NewRecorder()
		(*e.H()).ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), api.CodeMFARequired) {
			t.Fatalf("MFA-pending session on %s: %d %s", route, w.Code, w.Body.String())
		}
	}
}

// /environments/{environment} names a stage of the app's project, whose own
// key the route then uses (ADR-590 amendment 2026-12-18); any other name is
// not found, and production is the app itself. The query parameter an older
// apid would ignore selects nothing.
func TestDataAPIMCPRoutesResolveTheEnvironment(t *testing.T) {
	env := apidserver.NewSourceRefTestServer(t, api.PlanPro, "mcp-api", 9005)
	serve := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(`{"operation":"select","relation":"notes"}`))
		r.Header.Set("Authorization", "Bearer "+*env.Key())
		w := httptest.NewRecorder()
		(*env.H()).ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/v1/apps/mcp-api/environments/staging/data-api/mcp", "/v1/apps/mcp-api/environments/staging/data-api/mcp/agents"} {
		if w := serve(http.MethodGet, path); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "no such environment") {
			t.Fatalf("GET %s = %d %s", path, w.Code, w.Body)
		}
	}
	production := serve(http.MethodGet, "/v1/apps/mcp-api/data-api/mcp")
	for _, name := range []string{"production", "default"} {
		w := serve(http.MethodGet, "/v1/apps/mcp-api/environments/"+name+"/data-api/mcp")
		if w.Code != production.Code {
			t.Fatalf("environment %s = %d %s, production = %d %s", name, w.Code, w.Body, production.Code, production.Body)
		}
	}
	if w := serve(http.MethodGet, "/v1/apps/mcp-api/data-api/mcp?environment=staging"); w.Code != production.Code {
		t.Fatalf("?environment=staging = %d %s, want production's %d", w.Code, w.Body, production.Code)
	}
}
