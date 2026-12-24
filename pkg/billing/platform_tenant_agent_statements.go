package billing

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// AddTenantAgentStatementLines bills hosted agent runs on a tenant revision
// (ADR-20261222164500 §4): one line per agent, offer revision and price,
// whose units are runs. Usage-priced runs have no unit price, so their line
// carries price 0 and their total. Offers are priced in USD only.
func AddTenantAgentStatementLines(in *state.PlatformTenantStatementInput, delta []state.PlatformTenantAgentRuns) error {
	if len(delta) == 0 {
		return nil
	}
	if in.Currency != "" && in.Currency != api.BillingCurrency {
		return ErrMixedTenantCurrency
	}
	in.Currency = api.BillingCurrency
	for _, runs := range delta {
		amount := runs.AmountMillicents
		if !addsWithinInt64(in.BillableUnits, runs.Runs) || !addsWithinInt64(in.AmountMillicents, amount) {
			return fmt.Errorf("platform tenant statement total overflow")
		}
		in.BillableUnits += runs.Runs
		in.AmountMillicents += amount
		in.Lines = append(in.Lines, state.PlatformTenantStatementLine{AgentID: runs.AgentID, AgentOfferRevision: runs.OfferRevision,
			WindowStart: runs.WindowStart, WindowEnd: runs.WindowEnd, BillableUnits: runs.Runs, Currency: api.BillingCurrency,
			PriceMillicentsPerUnit: runs.PriceMillicents, AmountMillicents: amount})
	}
	return nil
}
