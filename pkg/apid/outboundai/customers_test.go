package outboundai

// adr: 20261212122309 — usage by customer lists one UTC day of AI spend
// per platform tenant, most expensive first, and filters by UUID or ref.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestGetCustomerUsage(t *testing.T) {
	service, store, acct, integrationID := newTestService(t)
	tenant, _, err := store.CreatePlatformTenant(context.Background(), acct.ID, "acme", "Acme", 250)
	if err != nil {
		t.Fatal(err)
	}
	gone := uuid.NewString()
	today := time.Now().UTC().Format("2006-01-02")
	store.SeedOutboundAICustomerUsage(integrationID, today,
		state.OutboundAICustomerUsageItem{PlatformTenantID: gone, Requests: 1, InputTokens: 10, OutputTokens: 5, CostMillicents: 3},
		state.OutboundAICustomerUsageItem{PlatformTenantID: tenant.ID, Requests: 2, InputTokens: 100, OutputTokens: 50,
			CachedInputTokens: 40, CostMillicents: 90})
	get := func(query string) (*httptest.ResponseRecorder, api.OutboundAICustomerUsageResponse) {
		w := serve(service.GetCustomerUsage, acct, http.MethodGet, "/v1/outbound/integrations/x/ai-usage/customers"+query, integrationID, "")
		var out api.OutboundAICustomerUsageResponse
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}
	w, page := get("")
	if w.Code != http.StatusOK || page.TrackedCustomers != 2 || len(page.Items) != 2 || page.Items[0].PlatformTenantID != tenant.ID ||
		page.Items[0].ExternalRef != "acme" || page.Items[0].Name != "Acme" || page.Items[0].Tokens != 150 ||
		page.Items[0].CachedInputTokens != 40 || page.Items[1].PlatformTenantID != gone || page.Items[1].ExternalRef != "" {
		t.Fatalf("customers page = %d %s", w.Code, w.Body.String())
	}
	for _, query := range []string{"?customer=ref:acme", "?customer=" + tenant.ID} {
		if w, one := get(query); w.Code != http.StatusOK || len(one.Items) != 1 || one.Items[0].PlatformTenantID != tenant.ID {
			t.Errorf("customer %q = %d %s", query, w.Code, w.Body.String())
		}
	}
	if w, none := get("?customer=ref:nobody"); w.Code != http.StatusOK || len(none.Items) != 0 {
		t.Errorf("unknown ref = %d %s", w.Code, w.Body.String())
	}
	for _, query := range []string{"?limit=0", "?limit=1001", "?customer=acme", "?customer=ref:", "?date=2001-01-01", "?date=tomorrow"} {
		if w, _ := get(query); w.Code != http.StatusBadRequest {
			t.Errorf("customers %q = %d", query, w.Code)
		}
	}
	other := serve(service.GetCustomerUsage, state.Account{ID: uuid.NewString()}, http.MethodGet, "/v1/outbound/integrations/x/ai-usage/customers", integrationID, "")
	if other.Code != http.StatusNotFound {
		t.Fatalf("another account read the usage: %d", other.Code)
	}
}
