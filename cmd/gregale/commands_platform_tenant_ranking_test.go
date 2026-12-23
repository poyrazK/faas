package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209093623 — ranking passes sort, month and limit, and prints
// margin only where the server computed one.
func TestCmdPlatformTenantRanking(t *testing.T) {
	var paths []string
	margin := int64(-500)
	list := api.Customer360ListResponse{Sort: "margin", Customers: []api.Customer360ListEntry{
		{Customer: api.PlatformTenantResponse{ID: "t2", Name: "Beta", ExternalRef: "beta"}, CostCurrency: "USD", CostMillicents: 1000,
			RevenueCurrency: "USD", RevenueMillicents: 500, MarginMillicents: &margin, Issues: 3, OpenIssues: 1},
		{Customer: api.PlatformTenantResponse{ID: "t3", Name: "Gamma", ExternalRef: "gamma"}, CostCurrency: "USD"},
	}}
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if r.Method != http.MethodGet || r.URL.Path != "/v1/account/customers" {
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(list)
	})
	if code := main.CmdPlatformTenants([]string{"ranking", "--sort", "margin", "--month", "2026-11", "--limit", "10"}); code != 0 {
		t.Fatalf("ranking exit %d", code)
	}
	if len(paths) != 1 || paths[0] != "/v1/account/customers?limit=10&month=2026-11&sort=margin" {
		t.Fatalf("paths = %v", paths)
	}
	out := stdout.String()
	for _, want := range []string{"Beta", "1/3", "gamma"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	for _, bad := range [][]string{{"ranking", "--sort", "loudest"}, {"ranking", "--limit", "0"}, {"ranking", "--month", "Nov"}, {"ranking", "extra"}} {
		if code := main.CmdPlatformTenants(bad); code == 0 {
			t.Fatalf("%v exit 0", bad)
		}
	}
}

// adr: 20261220191127 — ranking accepts --sort health and prints the score
// column only when the server returned scores.
func TestCmdPlatformTenantRankingHealth(t *testing.T) {
	list := api.Customer360ListResponse{Sort: "health", Customers: []api.Customer360ListEntry{
		{Customer: api.PlatformTenantResponse{ID: "t2", Name: "Beta"}, Health: &api.CustomerHealthSummary{Score: 35, Band: api.CustomerHealthCritical}},
		{Customer: api.PlatformTenantResponse{ID: "t3", Name: "Gamma"}},
	}}
	var query string
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(list)
	})
	if code := main.CmdPlatformTenants([]string{"ranking", "--sort", "health"}); code != 0 {
		t.Fatalf("ranking exit %d", code)
	}
	if out := stdout.String(); !strings.Contains(query, "sort=health") || !strings.Contains(out, "HEALTH") || !strings.Contains(out, "35 critical") {
		t.Fatalf("query %q, output:\n%s", query, out)
	}
}

// adr: 20261223120000 — ranking accepts --sort upgrade, and the refusal
// column appears only when the server returned refusals.
func TestCmdPlatformTenantRankingUpgrade(t *testing.T) {
	list := api.Customer360ListResponse{Sort: "upgrade", Customers: []api.Customer360ListEntry{
		{Customer: api.PlatformTenantResponse{ID: "t2", Name: "Beta"}, UpgradeSignal: &api.CustomerUpgradeSummary{Signal: true, Refusals: 25, Days: 2}},
		{Customer: api.PlatformTenantResponse{ID: "t3", Name: "Gamma"}, UpgradeSignal: &api.CustomerUpgradeSummary{Refusals: 3, Days: 1}},
	}}
	var query string
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(list)
	})
	if code := main.CmdPlatformTenants([]string{"ranking", "--sort", "upgrade"}); code != 0 {
		t.Fatalf("ranking exit %d", code)
	}
	if out := stdout.String(); !strings.Contains(query, "sort=upgrade") || !strings.Contains(out, "REFUSED (7D)") ||
		!strings.Contains(out, "25 wants more") || strings.Contains(out, "3 wants more") || strings.Contains(out, "HEALTH") {
		t.Fatalf("query %q, output:\n%s", query, out)
	}
}
