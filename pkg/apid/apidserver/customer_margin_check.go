package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// runCustomerMarginCheck ranks the current month's customers of every
// account with an enabled negative-margin alert rule each
// CustomerMarginCheckInterval, and records the ones below zero for meterd's
// alert evaluator (ADR-20261209093623 amendment 1). Several apids may run
// it: each pass replaces an account's rows whole.
func (s *server) runCustomerMarginCheck(ctx context.Context) {
	t := time.NewTicker(api.CustomerMarginCheckInterval)
	defer t.Stop()
	for {
		s.checkCustomerMargins(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// checkCustomerMargins runs one pass and returns how many accounts it
// recorded.
func (s *server) checkCustomerMargins(ctx context.Context, now time.Time) int {
	st, ok := s.store.(state.CustomerMarginStore)
	if !ok {
		return 0
	}
	recorded := 0
	after := ""
	for seen := 0; seen < api.CustomerMarginChecksPerPass; {
		ids, err := st.CustomerMarginRuleAccounts(ctx, after, min(100, api.CustomerMarginChecksPerPass-seen))
		if err != nil {
			s.log.Warn("customer margin check: list accounts", "err", err)
			return recorded
		}
		for _, id := range ids {
			if s.checkCustomerMargin(ctx, st, id, now) {
				recorded++
			}
		}
		seen += len(ids)
		if len(ids) == 0 || ctx.Err() != nil {
			break
		}
		after = ids[len(ids)-1]
	}
	return recorded
}

func (s *server) checkCustomerMargin(ctx context.Context, st state.CustomerMarginStore, accountID string, now time.Time) bool {
	acct, err := s.store.AccountByID(ctx, accountID)
	if err != nil {
		s.log.Warn("customer margin check: load account", "account_id", accountID, "err", err)
		return false
	}
	if acct.Plan.ConsumerKeysPerApp() <= 0 {
		return false // the plan has no platform tenants, so no Customer 360
	}
	start, entries, ok := s.customers.NegativeMargins(ctx, acct, now)
	if !ok {
		return false // a partial ranking must not report a count
	}
	negatives := make([]state.CustomerMarginNegative, 0, len(entries))
	for _, e := range entries {
		negatives = append(negatives, state.CustomerMarginNegative{TenantID: e.Customer.ID,
			MarginMillicents: *e.MarginMillicents, CostMillicents: e.CostMillicents, RevenueMillicents: e.RevenueMillicents})
	}
	check := state.CustomerMarginCheck{AccountID: acct.ID, PeriodStart: start, CheckedAt: now, NegativeCustomers: int64(len(negatives))}
	if err := st.RecordCustomerMarginCheck(ctx, check, negatives); err != nil {
		s.log.Warn("customer margin check: record", "account_id", acct.ID, "err", err)
		return false
	}
	return true
}
