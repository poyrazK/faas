// adr: 20261225143614
package main_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale mcp connection mandate` reads, sets and clears an agent's plan
// mandate, and an agent key's `gregale billing plan` uses the agent's own
// upgrade route rather than the admin one it can never call.
func TestMCPConnectionPlanMandate(t *testing.T) {
	const mandatePath = "/v1/agent-connections/key-1/plan-mandate"
	for _, tt := range []struct {
		name       string
		args       []string
		scopes     []string
		wantMethod string
		wantPath   string
		wantBody   string
		wantOut    string
		wantCode   int
	}{
		{name: "get", args: []string{"mcp", "connection", "mandate", "get", "key-1"}, wantMethod: http.MethodGet, wantPath: mandatePath, wantOut: "May upgrade to: pro, $30.00 a month before tax"},
		{name: "self", args: []string{"mcp", "connection", "mandate", "get", "--self"}, wantMethod: http.MethodGet, wantPath: "/v1/agent-connections/self/plan-mandate"},
		{name: "set", args: []string{"mcp", "connection", "mandate", "set", "key-1", "--max-plan", "pro", "--days", "30"}, wantMethod: http.MethodPut, wantPath: mandatePath, wantBody: `{"max_plan":"pro","expires_in_days":30}`},
		{name: "clear", args: []string{"mcp", "connection", "mandate", "set", "key-1", "--clear"}, wantMethod: http.MethodDelete, wantPath: mandatePath, wantOut: "No plan mandate"},
		{name: "set and clear", args: []string{"mcp", "connection", "mandate", "set", "key-1", "--max-plan", "pro", "--clear"}, wantCode: 1},
		{name: "self cannot set", args: []string{"mcp", "connection", "mandate", "set", "--self", "--max-plan", "pro"}, wantCode: 1},
		{name: "extra argument", args: []string{"mcp", "connection", "mandate", "set", "key-1", "key-2", "--max-plan", "pro"}, wantCode: 1},
		{name: "no id", args: []string{"mcp", "connection", "mandate", "get"}, wantCode: 1},
		{name: "agent upgrades", args: []string{"billing", "plan", "hobby"}, scopes: []string{api.ScopeAgent, api.ScopeAppsRead}, wantMethod: http.MethodPost, wantPath: "/v1/agent-connections/self/plan-upgrade", wantBody: `{"plan":"hobby"}`},
		{name: "agent cannot upgrade an organization", args: []string{"--org", "acme", "billing", "plan", "hobby"}, scopes: []string{api.ScopeAgent, api.ScopeAppsRead}, wantCode: 1},
		{name: "person upgrades", args: []string{"billing", "plan", "hobby"}, scopes: []string{api.ScopeAdmin}, wantMethod: http.MethodPatch, wantPath: "/v1/account/plan", wantBody: `{"plan":"hobby"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			main.SetupCLIRegression(t)
			var mu sync.Mutex
			var method, path, body string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/account" {
					_ = json.NewEncoder(w).Encode(api.AccountResponse{Plan: "free", KeyScopes: tt.scopes})
					return
				}
				raw, _ := io.ReadAll(r.Body)
				mu.Lock()
				method, path, body = r.Method, r.URL.RequestURI(), strings.TrimSpace(string(raw))
				mu.Unlock()
				switch {
				case r.Method == http.MethodDelete:
					w.WriteHeader(http.StatusNoContent)
				case strings.HasSuffix(r.URL.Path, "/plan-mandate"):
					_ = json.NewEncoder(w).Encode(api.AgentPlanMandateResponse{Active: true, MaxPlan: api.PlanPro, MaxMonthlyPriceCents: 3000, ExpiresAt: "2027-01-24T00:00:00Z"})
				default:
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(api.AccountResponse{Plan: "free", PlanChangeStatus: "pending_provider_confirmation", RequestedPlan: "hobby"})
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", main.TestAPIKey('a'))
			var buf bytes.Buffer
			old := *main.OsStdout
			*main.OsStdout = &buf
			code := main.Run(tt.args)
			*main.OsStdout = old
			if code != tt.wantCode {
				t.Fatalf("exit = %d, want %d\n%s", code, tt.wantCode, buf.String())
			}
			mu.Lock()
			defer mu.Unlock()
			if method != tt.wantMethod || path != tt.wantPath || body != tt.wantBody {
				t.Fatalf("request = %s %s %s; want %s %s %s", method, path, body, tt.wantMethod, tt.wantPath, tt.wantBody)
			}
			if !strings.Contains(buf.String(), tt.wantOut) {
				t.Fatalf("output %q lacks %q", buf.String(), tt.wantOut)
			}
		})
	}
}
