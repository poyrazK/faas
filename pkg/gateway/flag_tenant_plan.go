package gateway

// Tenant plan targeting, gateway half (ADR-20261217171317 §1). Each guest
// request with a verified customer carries X-Faas-Flag-Tenant-Plan: the name
// of the customer's tenant plan in effect, or "-" for none. SDKs read it as
// the gregale.tenant_plan attribute.
//
// The value is cached per customer like cohorts (flagCohortsTTL, the same
// lookup budget and retry); a plan assignment takes effect from the next
// minute (ADR-1307), so the TTL alone bounds staleness. A failed lookup
// stamps nothing, so the attribute reads as missing and no tenant_plan
// condition matches.

import "context"

// FlagTenantPlanLoader returns the name of the customer's tenant plan in
// effect, or "" for none.
type FlagTenantPlanLoader func(ctx context.Context, customerID string) (string, error)

// WithFlagTenantPlanLoader enables X-Faas-Flag-Tenant-Plan stamping. The
// cohort cache is reused with a one-name value; its deployment key is left
// empty because a plan does not depend on the deployment.
func (b *PGBackend) WithFlagTenantPlanLoader(load FlagTenantPlanLoader) *PGBackend {
	if load == nil {
		return b
	}
	b.flagTenantPlans = NewFlagCohortCache(func(ctx context.Context, _, customerID string) ([]string, error) {
		name, err := load(ctx, customerID)
		if err != nil || name == "" {
			return nil, err
		}
		return []string{name}, nil
	})
	return b
}

// FlagTenantPlanHeader implements flagTenantPlanSource.
func (b *PGBackend) FlagTenantPlanHeader(ctx context.Context, customerID string) string {
	if b == nil {
		return ""
	}
	return b.flagTenantPlans.Header(ctx, flagTenantPlanDeploymentKey, customerID)
}

// flagTenantPlanDeploymentKey fills the cohort cache's deployment slot, which
// must be non-empty.
const flagTenantPlanDeploymentKey = "tenant-plan"

// flagTenantPlanSource is the optional backend capability the handler stamps
// tenant plans from.
type flagTenantPlanSource interface {
	FlagTenantPlanHeader(ctx context.Context, customerID string) string
}
