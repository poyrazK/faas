package outbound

// adr: 20261218203421 — a customer's tenant plan sets its daily AI limits in
// every integration, between the customer's own limit (which wins) and the
// integration's per-customer default; a plan change applies at once.

import (
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAICustomerPlanLimitPrecedence(t *testing.T) {
	integrationDefault := int64(100)
	f := newAICustomerFixture(t, func(i *Integration) { i.AICustomerDailyTokenLimit = &integrationDefault })
	// The plan raises the customer above the integration's default: each
	// call settles 50 tokens, so the third (past 100) still fits 200.
	plan := int64(200)
	f.backend.SetAICustomerPlanLimit(f.tenant, &plan, nil)
	for i := range 3 {
		if got := f.call("ref:acme"); got.Code != http.StatusOK {
			t.Fatalf("call %d under the plan limit = %d %s", i+1, got.Code, got.Body.String())
		}
	}
	// The threshold event names the plan's limit: 150 of 200 is 75%, not yet.
	for _, e := range f.backend.AICustomerLimitEvents() {
		if e.Type == api.AIEventCustomerLimitThreshold {
			t.Fatalf("threshold published against the integration default: %+v", e)
		}
	}
	if got := f.call("ref:acme"); got.Code != http.StatusOK {
		t.Fatalf("fourth call (200 of 200) = %d", got.Code)
	}
	if got := f.call("ref:acme"); got.Code != http.StatusTooManyRequests {
		t.Fatalf("call over the plan limit = %d", got.Code)
	}
	events := f.backend.AICustomerLimitEvents()
	today := time.Now().UTC().Format("2006-01-02")
	if len(events) == 0 || events[0] != (AICustomerLimitEvent{IntegrationID: f.integration.ID, TenantID: f.tenant, UsageDate: today,
		Type: api.AIEventCustomerLimitThreshold, Limit: "tokens", Percent: 100}) {
		t.Fatalf("events = %+v; want the threshold against the plan's 200", events)
	}
	// The customer's own limit on the integration wins over the plan.
	own := int64(1_000)
	f.backend.SetAICustomerLimit(f.integration.ID, f.tenant, &own, nil)
	if got := f.call("ref:acme"); got.Code != http.StatusOK {
		t.Fatalf("call under the customer's own limit = %d", got.Code)
	}
	// Without its own limit or a plan limit, the integration default applies.
	f.backend.SetAICustomerLimit(f.integration.ID, f.tenant, nil, nil)
	f.backend.SetAICustomerPlanLimit(f.tenant, nil, nil)
	if got := f.call("ref:acme"); got.Code != http.StatusTooManyRequests {
		t.Fatalf("call over the integration default = %d", got.Code)
	}
}
