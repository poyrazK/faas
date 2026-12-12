package apidserver

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/financial"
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

func (h customersHost) ConsumerResponse(c state.APIConsumer) api.APIConsumerResponse {
	return consumerResponse(c)
}

// AppCosts sums each app's net allocated cost across the account's meters
// for the period, from the same report as GET /v1/account/financial/costs.
func (h customersHost) AppCosts(ctx context.Context, acct state.Account, start, end time.Time) (map[string]int64, string, error) {
	report, err := billing.ReadFinancialCosts(ctx, h.s.store, acct.ID, start, end)
	if err != nil {
		return nil, "", err
	}
	return appNetCosts(report), report.Currency, nil
}

func appNetCosts(report api.FinancialCostsResponse) map[string]int64 {
	out := map[string]int64{}
	for _, meter := range report.Meters {
		for _, contract := range meter.Accrued.Contracts {
			addAllocations(out, contract.Allocations)
		}
	}
	return out
}

func addAllocations(out map[string]int64, allocations []financial.Allocation) {
	for _, a := range allocations {
		if a.Attribution.AppID != "" {
			out[a.Attribution.AppID] += a.NetMillicents
		}
	}
}
