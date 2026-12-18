package gateway

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261217171317 §1: the tenant plan header carries the plan name, "-"
// for a customer on none, nothing without a customer or a loader, and is
// cached per customer.
func TestFlagTenantPlanHeader(t *testing.T) {
	var calls atomic.Int32
	plans := map[string]string{"cust-1": "pro"}
	b := (&PGBackend{}).WithFlagTenantPlanLoader(func(_ context.Context, customerID string) (string, error) {
		calls.Add(1)
		return plans[customerID], nil
	})
	ctx := context.Background()
	if got := b.FlagTenantPlanHeader(ctx, "cust-1"); got != "pro" {
		t.Fatalf("header = %q; want pro", got)
	}
	if got := b.FlagTenantPlanHeader(ctx, "cust-2"); got != "-" {
		t.Fatalf("header for a customer on no plan = %q; want -", got)
	}
	plans["cust-1"] = "scale"
	if got := b.FlagTenantPlanHeader(ctx, "cust-1"); got != "pro" || calls.Load() != 2 {
		t.Fatalf("cached lookup: header %q after %d calls", got, calls.Load())
	}
	if got := b.FlagTenantPlanHeader(ctx, ""); got != "" {
		t.Fatalf("header without a customer = %q", got)
	}
	if got := (&PGBackend{}).FlagTenantPlanHeader(ctx, "cust-1"); got != "" {
		t.Fatalf("header without a loader = %q", got)
	}
}

func TestFlagTenantPlanHeaderIsAGuestIdentityHeader(t *testing.T) {
	h := http.Header{}
	h.Set(api.FlagTenantPlanHeader, "forged")
	api.PlatformIdentity{FlagTenantPlan: "pro"}.ApplyGuestHeaders(h)
	if got := h.Get(api.FlagTenantPlanHeader); got != "pro" {
		t.Fatalf("header = %q; want the stamped value", got)
	}
	h = http.Header{}
	h.Set(api.FlagTenantPlanHeader, "forged")
	api.ClearGuestIdentityHeaders(h)
	if got := h.Get(api.FlagTenantPlanHeader); got != "" {
		t.Fatalf("a client-authored tenant plan header survived: %q", got)
	}
}
