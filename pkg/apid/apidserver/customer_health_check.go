package apidserver

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/outreach"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// customerHealthCapability gates the health score (ADR-20261220191127 §5).
const customerHealthCapability = "customer-health"

// upgradeSignalsCapability gates upgrade signals (ADR-20261223121500 §7).
const upgradeSignalsCapability = "upgrade-signals"

// customerOutreachCapability gates outreach emails (ADR-20261224150000 §8).
const customerOutreachCapability = "customer-outreach"

// runCustomerHealthCheck scores the platform tenants of every account with
// the customer-health capability on each CustomerHealthCheckInterval
// (ADR-20261220191127 §2), and publishes the upgrade signals of every account
// with upgrade-signals (ADR-20261223121500 §5). It then drafts outreach
// emails from both (ADR-20261224150000 §1). One replica runs a pass at a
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
	if messages, ok := s.store.(state.CustomerOutreachStore); ok {
		if _, err := messages.ExpireCustomerOutreach(ctx, now); err != nil {
			s.log.Warn("customer health check: expire outreach", "err", err)
		}
		if _, err := messages.PruneCustomerOutreach(ctx, now.AddDate(0, 0, -api.CustomerOutreachHistoryDays)); err != nil {
			s.log.Warn("customer health check: prune outreach", "err", err)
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
	n := 0
	if s.customerCapabilityOn(customerHealthCapability, acct) {
		if n, err = s.customers.ScoreAccountHealth(ctx, acct, now); err != nil {
			s.log.Warn("customer health check: score", "account_id", acct.ID, "scored", n, "err", err)
		}
	}
	if s.customerCapabilityOn(customerOutreachCapability, acct) {
		if made, err := s.outreach.DraftAccount(ctx, acct, now); err != nil {
			s.log.Warn("customer health check: outreach", "account_id", acct.ID, "created", made, "err", err)
		}
	}
	return n
}

// outreachHost adapts *server to outreach.Host.
type outreachHost struct{ s *server }

var _ outreach.Host = outreachHost{}

func (h outreachHost) Store() state.Store { return h.s.store }

func (h outreachHost) TenantsAllowed(w http.ResponseWriter, acct state.Account) bool {
	return customersHost(h).TenantsAllowed(w, acct)
}

func (h outreachHost) TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	return customersHost(h).TenantByPath(w, r, acct)
}

func (h outreachHost) LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool) {
	return h.s.loadApp(w, r, acct, slug)
}

func (h outreachHost) HealthEnabled(acct state.Account) bool {
	return h.s.customerCapabilityOn(customerHealthCapability, acct)
}

func (h outreachHost) UpgradeSignalsEnabled(acct state.Account) bool {
	return h.s.customerCapabilityOn(upgradeSignalsCapability, acct)
}

func (h outreachHost) SuggestPlan(ctx context.Context, acct state.Account, tenantID string, reasons []api.CustomerUpgradeReason) (*api.CustomerUpgradePlan, error) {
	return customersHost(h).SuggestPlan(ctx, acct, tenantID, reasons)
}

func (h outreachHost) Log() *slog.Logger { return h.s.log }

func (h outreachHost) Enabled(acct state.Account) bool {
	return acct.Plan.ConsumerKeysPerApp() > 0 && h.s.customerCapabilityOn(customerOutreachCapability, acct)
}

func (h outreachHost) PlanLink(ctx context.Context, acct state.Account, tenantID string, ttl time.Duration) (string, error) {
	if !acct.Plan.APIProductsAllowed() {
		return "", nil // its customers cannot pick a plan
	}
	return h.s.tenantPlans.PlanLink(ctx, acct.ID, tenantID, ttl)
}

func (h outreachHost) AppOrigin(app state.App) string { return appURLForDomain(app.Slug, h.s.domain) }

func (h outreachHost) PublicOrigin() string { return "https://" + h.s.platformHost() }

func (h outreachHost) Recipients() ([]*agekey.Recipient, error) {
	return accountRecipients(hostSecretRecipient())
}

func (h outreachHost) Identities() []*agekey.Identity { return accountIdentities() }

func (h outreachHost) ClientIP(r *http.Request) string { return middleware.ClientIP(r) }

func (h outreachHost) Audit(ctx context.Context, event, accountID string, fields map[string]any) {
	h.s.audit.Emit(ctx, event, &accountID, fields)
}

// runCustomerOutreachSender mails what is due each CustomerOutreachSendTick
// (ADR-20261224150000 §7). Every replica runs it: messages are leased.
func (s *server) runCustomerOutreachSender(ctx context.Context) {
	if _, ok := s.store.(state.CustomerOutreachStore); !ok {
		return
	}
	t := time.NewTicker(api.CustomerOutreachSendTick)
	defer t.Stop()
	for {
		s.outreach.SendDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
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
