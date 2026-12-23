package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// customerHealthCapability gates the health score (ADR-20261220191127 §5).
const customerHealthCapability = "customer-health"

// upgradeSignalsCapability gates upgrade signals (ADR-20261223120000 §7).
const upgradeSignalsCapability = "upgrade-signals"

// runCustomerHealthCheck scores the platform tenants of every account with
// the customer-health capability on each CustomerHealthCheckInterval
// (ADR-20261220191127 §2), and publishes the upgrade signals of every account
// with upgrade-signals (ADR-20261223120000 §5). One replica runs a pass at a
// time, so an event is not published twice.
func (s *server) runCustomerHealthCheck(ctx context.Context) {
	t := time.NewTicker(api.CustomerHealthCheckInterval)
	defer t.Stop()
	for {
		s.checkCustomerHealth(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// checkCustomerHealth runs one pass and returns how many tenants it scored.
func (s *server) checkCustomerHealth(ctx context.Context, now time.Time) int {
	st, ok := s.store.(state.PlatformTenantHealthStore)
	if !ok {
		return 0
	}
	release, acquired, err := st.TryAcquireCustomerHealthLock(ctx)
	if err != nil || !acquired {
		if err != nil {
			s.log.Warn("customer health check: lock", "err", err)
		}
		return 0
	}
	defer release(context.WithoutCancel(ctx))
	scored := 0
	for after := ""; ctx.Err() == nil; {
		ids, err := st.PlatformTenantHealthAccounts(ctx, after, 100)
		if err != nil {
			s.log.Warn("customer health check: list accounts", "err", err)
			break
		}
		for _, id := range ids {
			scored += s.checkAccountCustomerHealth(ctx, id, now)
		}
		if len(ids) < 100 {
			break
		}
		after = ids[len(ids)-1]
	}
	if _, err := st.PrunePlatformTenantHealthDays(ctx, now.AddDate(0, 0, -api.CustomerHealthHistoryDays)); err != nil {
		s.log.Warn("customer health check: prune days", "err", err)
	}
	if refusals, ok := s.store.(state.PlatformTenantRefusalStore); ok {
		if _, err := refusals.PrunePlatformTenantRefusals(ctx, now.AddDate(0, 0, -api.PlatformTenantRefusalDays)); err != nil {
			s.log.Warn("customer health check: prune refusals", "err", err)
		}
	}
	return scored
}

func (s *server) checkAccountCustomerHealth(ctx context.Context, accountID string, now time.Time) int {
	acct, err := s.store.AccountByID(ctx, accountID)
	if err != nil {
		s.log.Warn("customer health check: load account", "account_id", accountID, "err", err)
		return 0
	}
	if acct.Plan.ConsumerKeysPerApp() <= 0 {
		return 0
	}
	if s.customerCapabilityOn(upgradeSignalsCapability, acct) {
		if sent, err := s.customers.PublishUpgradeSignals(ctx, acct, now); err != nil {
			s.log.Warn("customer health check: upgrade signals", "account_id", acct.ID, "published", sent, "err", err)
		}
	}
	if !s.customerCapabilityOn(customerHealthCapability, acct) {
		return 0
	}
	n, err := s.customers.ScoreAccountHealth(ctx, acct, now)
	if err != nil {
		s.log.Warn("customer health check: score", "account_id", acct.ID, "scored", n, "err", err)
	}
	return n
}

// customerCapabilityOn decides a capability and its parent, Customer 360, for
// the account. Without a gate both are on.
func (s *server) customerCapabilityOn(capability string, acct state.Account) bool {
	if s.capGate == nil {
		return true
	}
	subject := platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)}
	return s.capGate.Enabled("customer-360", subject) && s.capGate.Enabled(capability, subject)
}
