// adr: 20261205134954 — data-api agents manages per-agent scopes and reads
// their activity from the audit trail.
package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const cliBotConnection = "55555555-5555-5555-5555-555555555555"

// dataAPIAgentsServer answers the agent routes and the audit trail, and
// records the scope request it was sent.
func dataAPIAgentsServer(t *testing.T, sent *api.DataAPIMCPAgentScopeRequest, calls *int) {
	t.Helper()
	scope := api.DataAPIMCPAgentScope{Name: "support-bot", ConnectionID: cliBotConnection, Tables: []string{"api.orders"}, Subject: "svc_support", ReadOnly: true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/apps/shop-data/data-api/mcp/agents/support-bot":
			_ = json.NewDecoder(r.Body).Decode(sent)
			_ = json.NewEncoder(w).Encode(scope)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/shop-data/data-api/mcp/agents":
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPAgentsResponse{App: "shop-data", Mode: api.DataAPIMCPAgentsOnlyListed, Agents: []api.DataAPIMCPAgentScope{scope}})
		case r.Method == http.MethodPut && r.URL.Path == "/v1/apps/shop-data/data-api/mcp/agents-mode":
			var req api.DataAPIMCPAgentsModeRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPAgentsResponse{App: "shop-data", Mode: req.Mode, Agents: []api.DataAPIMCPAgentScope{scope}})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/apps/shop-data/data-api/mcp/agents/support-bot":
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/v1/apps/shop-data":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-shop", Slug: "shop-data"})
		case r.URL.Path == "/v1/audit-events":
			// The CLI asks for each request kind of this app alone.
			prefix := r.URL.Query().Get("kind_prefix")
			if r.URL.Query().Get("app_id") != "app-shop" || !strings.HasPrefix(prefix, "data_api.mcp_") {
				t.Errorf("audit query %s", r.URL)
			}
			all := []api.AuditEventResponse{
				{At: "2026-12-05T10:03:00Z", Kind: "data_api.mcp_refused", Data: json.RawMessage(`{"app":"shop-data","operation":"select","target":"customers","agent":"support-bot","connection_id":"` + cliBotConnection + `","reason":"outside_scope"}`)},
				{At: "2026-12-05T10:01:00Z", Kind: "data_api.mcp_agent_scope_set", Data: json.RawMessage(`{"app":"shop-data","agent":"support-bot"}`)},
				{At: "2026-12-05T10:00:00Z", Kind: "data_api.mcp_write", Data: json.RawMessage(`{"app":"shop-data","operation":"insert","relation":"notes","status":201}`)},
			}
			out := api.ListAuditEventsResponse{Limit: 100, Events: []api.AuditEventResponse{}}
			for _, e := range all {
				if strings.HasPrefix(e.Kind, prefix) {
					out.Events = append(out.Events, e)
				}
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "owner-token")
}

func TestDataAPIAgentsCLI(t *testing.T) {
	var sent api.DataAPIMCPAgentScopeRequest
	var calls int
	dataAPIAgentsServer(t, &sent, &calls)
	stdout, stderr, restore := main.SwapIO(t)
	defer restore()

	if code := main.Run([]string{"data-api", "agents", "add", "shop-data", "support-bot", "--connection", cliBotConnection, "--tables", "orders, orders ,api.orders", "--subject", "svc_support", "--read-only"}); code != 0 {
		t.Fatalf("add exit=%d %s", code, stderr())
	}
	if strings.Join(sent.Tables, ",") != "api.orders,orders" || sent.Subject != "svc_support" || !sent.ReadOnly || sent.ConnectionID != cliBotConnection {
		t.Fatalf("sent scope %+v", sent)
	}
	if out := stdout.String(); !strings.Contains(out, "read-only, tables api.orders, no functions, as svc_support") || !strings.Contains(out, "No live connection") {
		t.Fatalf("add output %q", out)
	}
	stdout.Reset()
	if code := main.Run([]string{"data-api", "agents", "list", "shop-data"}); code != 0 || !strings.Contains(stdout.String(), "Only listed agents") || !strings.Contains(stdout.String(), "55555555 (gone)") {
		t.Fatalf("list exit=%d %q", code, stdout.String())
	}
	stdout.Reset()
	if code := main.Run([]string{"--json", "data-api", "agents", "mode", "shop-data", "all"}); code != 0 || !strings.Contains(stdout.String(), `"mode": "all"`) {
		t.Fatalf("mode exit=%d %q", code, stdout.String())
	}
	stdout.Reset()
	if code := main.Run([]string{"data-api", "agents", "remove", "shop-data", "support-bot"}); code != 0 || !strings.Contains(stdout.String(), "Removed support-bot") {
		t.Fatalf("remove exit=%d %q", code, stdout.String())
	}

	// Activity keeps this app's requests and refusals, not settings changes
	// or other apps.
	stdout.Reset()
	if code := main.Run([]string{"--json", "data-api", "agents", "activity", "shop-data"}); code != 0 {
		t.Fatalf("activity exit=%d %s", code, stderr())
	}
	var events []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &events); err != nil || len(events) != 2 || events[0]["reason"] != "outside_scope" || events[0]["target"] != "customers" || events[1]["target"] != "notes" {
		t.Fatalf("activity %s (%v)", stdout.String(), err)
	}
	stdout.Reset()
	if code := main.Run([]string{"data-api", "agents", "activity", "shop-data", "--agent", "support-bot"}); code != 0 || !strings.Contains(stdout.String(), "refused: outside scope") || strings.Contains(stdout.String(), "notes") {
		t.Fatalf("agent activity exit=%d %q", code, stdout.String())
	}
}

func TestDataAPIAgentsCLIRefusesBadInputOffline(t *testing.T) {
	var sent api.DataAPIMCPAgentScopeRequest
	var calls int
	dataAPIAgentsServer(t, &sent, &calls)
	_, _, restore := main.SwapIO(t)
	defer restore()
	for _, args := range [][]string{
		{"data-api", "agents", "add", "shop-data", "support-bot"},
		{"data-api", "agents", "add", "shop-data", "Support_Bot", "--connection", cliBotConnection},
		{"data-api", "agents", "add", "shop-data", "support-bot", "--connection", "not-a-uuid"},
		{"data-api", "agents", "add", "shop-data", "support-bot", "--connection", cliBotConnection, "--tables", "orders; drop"},
		{"data-api", "agents", "mode", "shop-data", "some"},
		{"data-api", "agents", "activity", "shop-data", "--limit", "101"},
		{"data-api", "agents", "activity", "shop-data", "--agent", "Bad Agent"},
		{"data-api", "agents", "rename", "shop-data"},
	} {
		if code := main.Run(args); code == 0 {
			t.Fatalf("%v accepted", args)
		}
	}
	if calls != 0 {
		t.Fatalf("bad input contacted the API %d times", calls)
	}
}
