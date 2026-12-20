package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// ADR-20261218203421: a tenant plan's AI terms. A PUT that leaves one out
// keeps it (clients from before them), an explicit null clears it, and
// assigning the plan copies the markup into the rate card it creates.
func TestPlatformTenantPlanAITerms(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	tenant := tenantJSON[api.PlatformTenantResponse](t, e, http.MethodPost, "/v1/account/platform-tenants",
		api.CreatePlatformTenantRequest{ExternalRef: "customer-ai", Name: "Customer AI"}, http.StatusCreated)
	tokens, cost, markup := int64(200_000), int64(500_000), int64(2_000)
	created := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPost, "/v1/account/platform-tenant-plans",
		api.PlatformTenantPlanRequest{Name: "pro-ai", Currency: "USD", PriceMillicentsPerUnit: 10,
			AICustomerDailyTokenLimit: &tokens, AICustomerDailyCostLimitMillicents: &cost, AIMarkupBasisPoints: &markup}, http.StatusCreated)
	if created.AICustomerDailyTokenLimit == nil || *created.AICustomerDailyTokenLimit != tokens || created.AIMarkupBasisPoints == nil ||
		*created.AIMarkupBasisPoints != markup {
		t.Fatalf("created = %+v", created)
	}
	for name, body := range map[string]api.PlatformTenantPlanRequest{
		"tokens":     {Name: "bad", Currency: "USD", AICustomerDailyTokenLimit: new(int64)},
		"markup EUR": {Name: "bad", Currency: "EUR", AIMarkupBasisPoints: &markup},
		"cost over":  {Name: "bad", Currency: "USD", AICustomerDailyCostLimitMillicents: &[]int64{api.MaxOutboundAICostMillicents + 1}[0]},
	} {
		if p := tenantJSON[api.Problem](t, e, http.MethodPost, "/v1/account/platform-tenant-plans", body, http.StatusUnprocessableEntity); p.Code != api.CodeValidation {
			t.Errorf("%s: %+v", name, p)
		}
	}

	path := "/v1/account/platform-tenant-plans/" + created.ID
	// A body from before the AI terms keeps them.
	kept := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPut, path,
		map[string]any{"name": "pro-ai", "currency": "USD", "price_millicents_per_unit": 20}, http.StatusOK)
	if kept.PriceMillicentsPerUnit != 20 || kept.AICustomerDailyTokenLimit == nil || *kept.AICustomerDailyTokenLimit != tokens ||
		kept.AICustomerDailyCostLimitMillicents == nil || kept.AIMarkupBasisPoints == nil {
		t.Fatalf("PUT without AI keys = %+v", kept)
	}
	// An explicit null clears one term; the others stay.
	cleared := tenantJSON[api.PlatformTenantPlanResponse](t, e, http.MethodPut, path,
		map[string]any{"name": "pro-ai", "currency": "USD", "price_millicents_per_unit": 20, "ai_customer_daily_token_limit": nil}, http.StatusOK)
	if cleared.AICustomerDailyTokenLimit != nil || cleared.AICustomerDailyCostLimitMillicents == nil || cleared.AIMarkupBasisPoints == nil {
		t.Fatalf("PUT with a null token limit = %+v", cleared)
	}
	// A kept markup is still checked against the new terms.
	if p := tenantJSON[api.Problem](t, e, http.MethodPut, path,
		map[string]any{"name": "pro-ai", "currency": "EUR", "price_millicents_per_unit": 20}, http.StatusUnprocessableEntity); p.Code != api.CodeValidation {
		t.Fatalf("EUR with a kept markup = %+v", p)
	}

	base := "/v1/account/platform-tenants/" + tenant.ID
	assignment := tenantJSON[api.PlatformTenantPlanAssignmentResponse](t, e, http.MethodPost, base+"/plan-assignments",
		api.AssignPlatformTenantPlanRequest{PlanID: created.ID}, http.StatusCreated)
	cards := tenantJSON[api.PlatformTenantRateCardListResponse](t, e, http.MethodGet, base+"/rate-cards", nil, http.StatusOK)
	if len(cards.RateCards) != 1 || cards.RateCards[0].ID != assignment.RateCardID || cards.RateCards[0].AIMarkupBasisPoints == nil ||
		*cards.RateCards[0].AIMarkupBasisPoints != markup {
		t.Fatalf("card = %+v; want the plan's markup copied", cards.RateCards)
	}
}
