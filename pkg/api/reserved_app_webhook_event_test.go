package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// An app's outbox must not send any event type Gregale itself delivers to a
// webhook, in any scope (event-driven hunt #16, async review round 12).
func TestReservedAppWebhookEvent(t *testing.T) {
	for _, tc := range []struct {
		typ  string
		want bool
	}{
		{"deployment.live", true},
		{"agent.approval.requested", true},
		{api.ExecutionFinishedWebhookEvent, true},
		{api.RunBudgetThresholdWebhookEvent, true},
		{api.ExecutionPipelineFinishedWebhookEvent, true},
		{"platform_tenant.statement.finalized", true},
		{"platform_tenant.customer.offboarded", true},
		{"operation.effect", true},
		{"order.paid", false},
		{"platform.tenant", false},
		{"execution.started", false},
	} {
		if got := api.ReservedAppWebhookEvent(tc.typ); got != tc.want {
			t.Errorf("ReservedAppWebhookEvent(%q) = %v, want %v", tc.typ, got, tc.want)
		}
	}
	for _, typ := range api.AllowedAccountWebhookEvents {
		if !api.ReservedAppWebhookEvent(typ) {
			t.Errorf("account event %q is not reserved", typ)
		}
	}
}
