package customers

import "github.com/onebox-faas/faas/pkg/state"

// FlagConditional exposes flagConditional to the external tests.
var FlagConditional = flagConditional

// PickHealthTenants runs a health pass's tenant pick over tenants with the
// stored scores, requests in the last window and signals given, and returns
// the IDs it keeps, in order.
func PickHealthTenants(tenants []state.PlatformTenant, stored map[string]state.PlatformTenantHealth, last map[string]int64,
	signals state.PlatformTenantHealthSignals) []string {
	p := healthPass{tenants: tenants, stored: stored, last: last, signals: signals}
	p.pickTenants()
	ids := make([]string, 0, len(p.tenants))
	for _, t := range p.tenants {
		ids = append(ids, t.ID)
	}
	return ids
}

// UpgradeDue reports whether a signal publishes at now.
var UpgradeDue = upgradeDue
