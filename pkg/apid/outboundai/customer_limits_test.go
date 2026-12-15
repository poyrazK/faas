package outboundai

// adr: 20261212122309 — slice 4: an integration's per-customer AI limits
// are listed with its defaults, set per customer by UUID or ref, capped,
// and removed; the policy route stores the defaults.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func serveCustomerLimit(handler func(http.ResponseWriter, *http.Request, state.Account), acct state.Account, method, integrationID,
	customer, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/v1/outbound/integrations/x/ai-customer-limits/"+customer, strings.NewReader(body))
	r.SetPathValue("integration", integrationID)
	r.SetPathValue("customer", customer)
	w := httptest.NewRecorder()
	handler(w, r, acct)
	return w
}

func TestCustomerLimits(t *testing.T) {
	service, store, acct, integrationID := newTestService(t)
	ctx := context.Background()
	tenant, _, err := store.CreatePlatformTenant(ctx, acct.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	put := func(customer, body string) *httptest.ResponseRecorder {
		return serveCustomerLimit(service.PutCustomerLimit, acct, http.MethodPut, integrationID, customer, body)
	}
	if w := put("ref:acme", `{"daily_token_limit":1000}`); w.Code != http.StatusBadRequest {
		t.Fatalf("a limit without AI handling = %d %s", w.Code, w.Body.String())
	}
	policy := serve(service.PutPolicy, acct, http.MethodPut, "/v1/outbound/integrations/x/ai", integrationID,
		`{"ai_provider":"openai","customer_daily_token_limit":500,"customer_daily_cost_limit_millicents":2000}`)
	if policy.Code != http.StatusNoContent {
		t.Fatalf("policy = %d %s", policy.Code, policy.Body.String())
	}
	w := put("ref:acme", `{"daily_token_limit":1000}`)
	var limit api.OutboundAICustomerLimit
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &limit) != nil || limit.PlatformTenantID != tenant.ID ||
		limit.Name != "Acme" || limit.DailyTokenLimit == nil || *limit.DailyTokenLimit != 1000 || limit.DailyCostLimitMillicents != nil {
		t.Fatalf("put = %d %s", w.Code, w.Body.String())
	}
	list := serve(service.ListCustomerLimits, acct, http.MethodGet, "/v1/outbound/integrations/x/ai-customer-limits", integrationID, "")
	var listed api.OutboundAICustomerLimits
	if list.Code != http.StatusOK || json.Unmarshal(list.Body.Bytes(), &listed) != nil || len(listed.Limits) != 1 ||
		listed.CustomerDailyTokenLimit == nil || *listed.CustomerDailyTokenLimit != 500 ||
		listed.CustomerDailyCostLimitMillicents == nil || *listed.CustomerDailyCostLimitMillicents != 2000 {
		t.Fatalf("list = %d %s", list.Code, list.Body.String())
	}
	for customer, body := range map[string]string{
		"ref:acme": `{}`, tenant.ID: `{"daily_token_limit":0}`, "acme": `{"daily_token_limit":5}`,
	} {
		if w := put(customer, body); w.Code != http.StatusBadRequest {
			t.Errorf("put %q %s = %d", customer, body, w.Code)
		}
	}
	if w := put("ref:nobody", `{"daily_token_limit":5}`); w.Code != http.StatusNotFound {
		t.Errorf("unknown customer = %d", w.Code)
	}
	del := func(customer string) int {
		return serveCustomerLimit(service.DeleteCustomerLimit, acct, http.MethodDelete, integrationID, customer, "").Code
	}
	if code := del(tenant.ID); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	if code := del(tenant.ID); code != http.StatusNotFound {
		t.Fatalf("second delete = %d", code)
	}
	other := serve(service.ListCustomerLimits, state.Account{ID: uuid.NewString()}, http.MethodGet, "/", integrationID, "")
	if other.Code != http.StatusNotFound {
		t.Fatalf("another account listed the limits: %d", other.Code)
	}
}

func TestCustomerLimitsFull(t *testing.T) {
	w := httptest.NewRecorder()
	writeCustomerLimitsFull(w)
	var problem api.Problem
	if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != CodeAICustomerLimitsFull ||
		problem.Limit == nil || *problem.Limit != api.OutboundAICustomerLimitsPerIntegration || problem.DocsURL == "" {
		t.Fatalf("full = %d %s", w.Code, w.Body.String())
	}
}

// A policy PUT that names no per-customer field keeps the stored defaults,
// as an N-1 client's would; customer_limits_set with none clears them
// (code review of #8792).
func TestPolicyKeepsCustomerLimits(t *testing.T) {
	service, _, acct, integrationID := newTestService(t)
	put := func(body string) {
		t.Helper()
		if w := serve(service.PutPolicy, acct, http.MethodPut, "/v1/outbound/integrations/x/ai", integrationID, body); w.Code != http.StatusNoContent {
			t.Fatalf("policy %s = %d %s", body, w.Code, w.Body.String())
		}
	}
	defaults := func() api.OutboundAICustomerLimits {
		t.Helper()
		var listed api.OutboundAICustomerLimits
		w := serve(service.ListCustomerLimits, acct, http.MethodGet, "/v1/outbound/integrations/x/ai-customer-limits", integrationID, "")
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &listed) != nil {
			t.Fatalf("list = %d %s", w.Code, w.Body.String())
		}
		return listed
	}
	put(`{"ai_provider":"openai","customer_daily_token_limit":500}`)
	put(`{"ai_provider":"openai","daily_token_limit":100000}`)
	if got := defaults(); got.CustomerDailyTokenLimit == nil || *got.CustomerDailyTokenLimit != 500 {
		t.Fatalf("a PUT naming no customer field = %+v, want the default kept", got)
	}
	put(`{"ai_provider":"openai","customer_limits_set":true}`)
	if got := defaults(); got.CustomerDailyTokenLimit != nil || got.CustomerDailyCostLimitMillicents != nil {
		t.Fatalf("customer_limits_set with none = %+v, want cleared", got)
	}
}
