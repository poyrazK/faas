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

// adr: 1307 — plan-create sends weights and the budget, plan-update keeps
// terms it was not given, and set-plan resolves the plan by name.
func TestCmdPlatformTenantPlans(t *testing.T) {
	t.Setenv("FAAS_API_MONETIZATION_ENABLED", "1") // adr: 20261018090210 — exercises released monetization
	var created, updated api.PlatformTenantPlanRequest
	var assigned api.AssignPlatformTenantPlanRequest
	existing := api.PlatformTenantPlanResponse{ID: "p1", Name: "growth", Currency: "EUR", PriceMillicentsPerUnit: 20,
		RouteWeights: map[string]int64{"POST /generate": 5}, RequestBudget: &api.PlatformTenantPlanBudget{MaxRequestsPerMinute: 600, MaxRequestsPerDay: 100000}}
	stdout := withConsumersTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/account/platform-tenant-plans":
			_ = json.NewDecoder(r.Body).Decode(&created)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(existing)
		case "GET /v1/account/platform-tenant-plans":
			_ = json.NewEncoder(w).Encode(api.PlatformTenantPlanListResponse{Plans: []api.PlatformTenantPlanResponse{existing}})
		case "PUT /v1/account/platform-tenant-plans/p1":
			_ = json.NewDecoder(r.Body).Decode(&updated)
			_ = json.NewEncoder(w).Encode(existing)
		case "POST /v1/account/platform-tenants/t1/plan-assignments":
			_ = json.NewDecoder(r.Body).Decode(&assigned)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.PlatformTenantPlanAssignmentResponse{ID: "a1", TenantID: "t1", PlanID: "p1", PlanName: "growth",
				RateCardID: "c1", EffectiveFrom: time.Date(2026, 10, 14, 9, 0, 0, 0, time.UTC)})
		case "POST /v1/account/platform-tenants/t1/upgrade-link":
			expires := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
			_ = json.NewEncoder(w).Encode(api.PlatformTenantUpgradeLinkResponse{URL: "https://gregale.example/v1/platform-tenant-upgrade?token=tup1.x", ExpiresAt: &expires})
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	if code := main.CmdPlatformTenants([]string{"plan-create", "--name", "growth", "--price-millicents", "20", "--weight", "POST /generate=5",
		"--max-requests-per-minute", "600", "--max-requests-per-day", "100000"}); code != 0 {
		t.Fatalf("plan-create exit %d", code)
	}
	if created.Name != "growth" || created.Currency != "EUR" || created.RouteWeights["POST /generate"] != 5 || created.RequestBudget == nil ||
		created.RequestBudget.MaxRequestsPerDay != 100000 {
		t.Fatalf("created = %+v", created)
	}
	if code := main.CmdPlatformTenants([]string{"plan-update", "--plan", "growth", "--price-millicents", "30"}); code != 0 {
		t.Fatalf("plan-update exit %d", code)
	}
	if updated.PriceMillicentsPerUnit != 30 || updated.RouteWeights["POST /generate"] != 5 || updated.RequestBudget == nil {
		t.Fatalf("updated = %+v, want the price changed and the rest kept", updated)
	}
	// adr: 20261218203421 — AI terms: plan-update keeps the plan's, "none" clears one.
	tokens, markup := int64(50000), int64(2000)
	existing.AICustomerDailyTokenLimit, existing.AIMarkupBasisPoints = &tokens, &markup
	updated = api.PlatformTenantPlanRequest{}
	if code := main.CmdPlatformTenants([]string{"plan-update", "--plan", "growth", "--ai-daily-tokens", "none",
		"--ai-daily-cost-millicents", "900000"}); code != 0 {
		t.Fatalf("plan-update ai exit %d", code)
	}
	if updated.AICustomerDailyTokenLimit != nil || updated.AICustomerDailyCostLimitMillicents == nil ||
		*updated.AICustomerDailyCostLimitMillicents != 900000 || updated.AIMarkupBasisPoints == nil || *updated.AIMarkupBasisPoints != 2000 {
		t.Fatalf("updated = %+v, want tokens cleared, cost set, markup kept", updated)
	}
	if code := main.CmdPlatformTenants([]string{"plan-update", "--plan", "growth", "--ai-daily-tokens", "lots"}); code == 0 {
		t.Fatal("plan-update with a non-numeric AI limit succeeded")
	}
	if code := main.CmdPlatformTenants([]string{"set-plan", "--id", "t1", "--plan", "growth"}); code != 0 {
		t.Fatalf("set-plan exit %d", code)
	}
	if assigned.PlanID != "p1" || !strings.Contains(stdout.String(), "c1") {
		t.Fatalf("assigned = %+v, out = %s", assigned, stdout)
	}
	if code := main.CmdPlatformTenants([]string{"plan-create", "--name", "x", "--max-requests-per-minute", "5"}); code == 0 {
		t.Fatal("plan-create with half a budget succeeded")
	}
	// adr: 20261219084814 — a self-serve rank is kept by plan-update, set by
	// a number and cleared by none.
	rank := 2
	existing.SelfServeRank = &rank
	updated = api.PlatformTenantPlanRequest{}
	if code := main.CmdPlatformTenants([]string{"plan-update", "--plan", "growth", "--price-millicents", "40"}); code != 0 {
		t.Fatalf("plan-update exit %d", code)
	}
	if updated.SelfServeRank == nil || *updated.SelfServeRank != 2 {
		t.Fatalf("updated = %+v, want the rank kept", updated)
	}
	if code := main.CmdPlatformTenants([]string{"plan-update", "--plan", "growth", "--self-serve-rank", "none"}); code != 0 || updated.SelfServeRank != nil {
		t.Fatalf("plan-update none exit %d, rank %v", code, updated.SelfServeRank)
	}
	if code := main.CmdPlatformTenants([]string{"plan-create", "--name", "top", "--self-serve-rank", "5"}); code != 0 ||
		created.SelfServeRank == nil || *created.SelfServeRank != 5 {
		t.Fatalf("plan-create rank exit %d, rank %v", code, created.SelfServeRank)
	}
	if code := main.CmdPlatformTenants([]string{"plan-update", "--plan", "growth", "--self-serve-rank", "21"}); code == 0 {
		t.Fatal("plan-update with a rank over 20 succeeded")
	}
	if code := main.CmdPlatformTenants([]string{"upgrade-link", "--id", "t1"}); code != 0 ||
		!strings.Contains(stdout.String(), "platform-tenant-upgrade?token=tup1.x") {
		t.Fatalf("upgrade-link exit %d, out = %s", code, stdout)
	}
}
