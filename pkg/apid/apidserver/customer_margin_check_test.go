package apidserver_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209093623 — amendment 1: the margin pass ranks only accounts
// with an enabled negative-margin rule, and records nothing when a part of
// the ranking (here usage and cost, which the in-memory store cannot read)
// is unavailable, so meterd reads no data rather than a false zero.
func TestCustomerMarginCheckSkipsPartialRanking(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, srv, acct := *e.Store(), *e.S(), *e.Acct()
	ctx := context.Background()
	now := time.Now().UTC()
	if got := srv.CheckCustomerMarginsForTest(ctx, now); got != 0 {
		t.Fatalf("recorded %d accounts with no rule", got)
	}
	if _, _, err := store.CreatePlatformTenant(ctx, acct.ID, "acme", "Acme", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAlertRule(ctx, state.AlertRule{AccountID: acct.ID, Name: "margin",
		Metric: state.AlertMetricNegativeMarginCustomers, Comparison: state.AlertGt, WindowSpec: "1h",
		Action: state.AlertActionWebhook, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if got := srv.CheckCustomerMarginsForTest(ctx, now); got != 0 {
		t.Fatalf("recorded %d accounts from a partial ranking", got)
	}
	if _, _, found, err := store.CustomerMarginCheck(ctx, acct.ID, 5); err != nil || found {
		t.Fatalf("check found=%v err=%v, want none", found, err)
	}
}
