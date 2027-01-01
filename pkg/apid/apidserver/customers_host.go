package apidserver

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// customersHost adapts *server to customers.Host (ADR-982,
// ADR-20261209093623).
type customersHost struct{ s *server }

var _ customers.Host = customersHost{}

func (h customersHost) Store() state.Store { return h.s.store }

func (h customersHost) Log() *slog.Logger { return h.s.log }

func (h customersHost) TenantsAllowed(w http.ResponseWriter, acct state.Account) bool {
	_, ok := h.s.platformTenantStore(w, acct)
	return ok
}

func (h customersHost) TenantByPath(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PlatformTenant, bool) {
	tenants, ok := h.s.platformTenantStore(w, acct)
	if !ok {
		return state.PlatformTenant{}, false
	}
	return h.s.platformTenantByPath(w, r, acct, tenants)
}

func (h customersHost) FlagsEnabled(r *http.Request, acct state.Account) bool {
	return h.s.platformFlagFor(platformflags.CustomerFlags, flagSubject(r, acct))
}

func (h customersHost) HealthEnabled(r *http.Request, acct state.Account) bool {
	if h.s.capGate == nil {
		return true
	}
	subject := flagSubject(r, acct)
	return h.s.capGate.Enabled("customer-360", subject) && h.s.capGate.Enabled(customerHealthCapability, subject)
}

func (h customersHost) UpgradeSignalsEnabled(r *http.Request, acct state.Account) bool {
	if h.s.capGate == nil {
		return true
	}
	subject := flagSubject(r, acct)
	return h.s.capGate.Enabled("customer-360", subject) && h.s.capGate.Enabled(upgradeSignalsCapability, subject)
}

func (h customersHost) OutreachEnabled(r *http.Request, acct state.Account) bool {
	if h.s.capGate == nil {
		return true
	}
	subject := flagSubject(r, acct)
	return h.s.capGate.Enabled("customer-360", subject) && h.s.capGate.Enabled(customerOutreachCapability, subject)
}

func (h customersHost) SuggestPlan(ctx context.Context, acct state.Account, tenantID string, reasons []api.CustomerUpgradeReason) (*api.CustomerUpgradePlan, error) {
	if !acct.Plan.APIProductsAllowed() {
		return nil, nil // its customers cannot pick a plan
	}
	return h.s.tenantPlans.SuggestPlan(ctx, acct.ID, tenantID, reasons)
}

func (h customersHost) ConsumerResponse(c state.APIConsumer) api.APIConsumerResponse {
	return consumerResponse(c)
}

// AppCosts prices each app for the period from the same report as
// GET /v1/account/financial/costs, plus the account plan's fee shared by
// compute (ADR-20261209093623 amendment 1).
func (h customersHost) AppCosts(ctx context.Context, acct state.Account, start, end time.Time) (customers.AppCosts, error) {
	report, err := billing.ReadFinancialCosts(ctx, h.s.store, acct.ID, start, end)
	if err != nil {
		return customers.AppCosts{}, err
	}
	var fee int64
	if limits, ok := api.LimitsFor(acct.Plan); ok {
		fee = limits.PriceMillicents
	}
	return customers.AppCostsFromReport(report, fee), nil
}
