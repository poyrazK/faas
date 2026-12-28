package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209093623 — overview addresses a customer by UUID or external
// reference, passes the month, and prints cost, margin and issues.
func TestCmdPlatformTenantOverview(t *testing.T) {
	var paths []string
	margin := int64(37_000)
	report := api.Customer360Response{
		Customer:    api.PlatformTenantResponse{ID: "t1", ExternalRef: "customer-42", Name: "Customer 42", Status: "active"},
		PeriodStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), PeriodEnd: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Billing: api.Customer360Billing{Currency: "USD", RevenueMillicents: 50_000},
		Usage:   api.Customer360Usage{Requests: 15, Apps: []api.Customer360AppUsage{{AppID: "a1", AppName: "api", Requests: 15, CostMillicents: 13_000}}},
		Cost: api.Customer360Cost{Method: api.Customer360CostMethod, Currency: "USD", CostMillicents: 13_000, MarginMillicents: &margin,
			ComputeCostMillicents: 9_000, AICostMillicents: 4_000},
		AI: api.Customer360AI{Currency: "USD", Requests: 2, Tokens: 300, CostMillicents: 4_000,
			Usage: []api.Customer360AIUsage{{IntegrationID: "ai1", IntegrationName: "openai", AppID: "a1", AppName: "api", Requests: 2, Tokens: 300, CostMillicents: 4_000}}},
		Agents: &api.Customer360Agents{Currency: "USD", Runs: 3, Succeeded: 2, Failed: 1, AICostMillicents: 2_000, ComputeCostMillicents: 700,
			Usage: []api.Customer360AgentUsage{{AgentID: "g1", AgentName: "triage", Runs: 3, Succeeded: 2, Failed: 1, AICostMillicents: 2_000}}},
		Issues: []api.Customer360Issue{{ID: "i1", AppName: "api", State: "open", Title: "TypeError in checkout", Events: 3}},
	}
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/v1/account/customers/") {
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(report)
	})
	if code := main.CmdPlatformTenants([]string{"overview", "--external-ref", "customer-42", "--month", "2026-11"}); code != 0 {
		t.Fatalf("overview exit %d", code)
	}
	if code := main.CmdPlatformTenants([]string{"overview", "--id", "t1"}); code != 0 {
		t.Fatalf("overview --id exit %d", code)
	}
	if len(paths) != 2 || paths[0] != "/v1/account/customers/ref:customer-42?month=2026-11" || paths[1] != "/v1/account/customers/t1" {
		t.Fatalf("paths = %v", paths)
	}
	out := stdout.String()
	for _, want := range []string{"Customer 42", "Margin:", "TypeError in checkout", "api", "AI gateway: 2 requests, 300 tokens", "openai",
		"Agent runs: 3 finished, 2 succeeded", "MEMORY COST", "triage"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	// --user sends only the sub's SHA-256 and prints the user's apps.
	seen := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	report.Usage.Apps[0].Users, report.Usage.Apps[0].AffectedUsers = 4, 1
	report.User = &api.Customer360User{Requests: 6, Errors: 1, LastSeenAt: &seen,
		Apps: []api.Customer360UserApp{{AppID: "a1", AppName: "api", Requests: 6, Errors: 1, LastSeenAt: seen}}}
	stdout.Reset()
	if code := main.CmdPlatformTenants([]string{"overview", "--id", "t1", "--user", "user_2b9f"}); code != 0 {
		t.Fatalf("overview --user exit %d", code)
	}
	if want := "/v1/account/customers/t1?user_hash=" + api.SubjectHash("user_2b9f"); paths[2] != want || strings.Contains(paths[2], "user_2b9f") {
		t.Fatalf("user path = %s, want %s", paths[2], want)
	}
	for _, want := range []string{"4 (1)", "User: 6 requests, 1 errors"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, stdout.String())
		}
	}
	for _, bad := range [][]string{{"overview"}, {"overview", "--id", "t1", "--external-ref", "x"}, {"overview", "--id", "t1", "--month", "Nov"}} {
		if code := main.CmdPlatformTenants(bad); code == 0 {
			t.Fatalf("%v exit 0", bad)
		}
	}
}
