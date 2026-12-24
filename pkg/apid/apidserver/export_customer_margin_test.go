package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// CheckCustomerMarginsForTest runs one customer margin check pass and
// returns how many accounts it recorded.
func (s *server) CheckCustomerMarginsForTest(ctx context.Context, now time.Time) int {
	return s.checkCustomerMargins(ctx, now)
}

// CheckCustomerHealthForTest runs one customer health pass and returns how
// many tenants it scored.
func (s *server) CheckCustomerHealthForTest(ctx context.Context, now time.Time) int {
	return s.checkCustomerHealth(ctx, now)
}

// SetCustomersNowForTest sets the clock Customer 360 reads with.
func (s *server) SetCustomersNowForTest(now func() time.Time) { s.customers.Now = now }

// SuggestUpgradePlanForTest names the plan an upgrade signal suggests.
func (s *server) SuggestUpgradePlanForTest(ctx context.Context, acct state.Account, tenantID string, reasons []api.CustomerUpgradeReason) (*api.CustomerUpgradePlan, error) {
	return customersHost{s}.SuggestPlan(ctx, acct, tenantID, reasons)
}
