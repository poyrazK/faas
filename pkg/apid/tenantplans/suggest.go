package tenantplans

import (
	"context"
	"errors"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// SuggestPlan returns the smallest self-serve plan above the tenant's own
// that would have allowed what it was refused, or nil when none would
// (ADR-20261223120000 §4): the tenant is on the top plan or a custom one,
// API monetization is not released, or only its own spend cap refused it.
func (s *Service) SuggestPlan(ctx context.Context, accountID, tenantID string, reasons []api.CustomerUpgradeReason) (*api.CustomerUpgradePlan, error) {
	if !s.Host.Released(accountID) {
		return nil, nil
	}
	tenant, err := s.tenant(ctx, accountID, tenantID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	view, err := s.loadSelfServe(ctx, accountID, tenant)
	if err != nil || !view.canChange {
		return nil, err
	}
	var budget state.PlatformTenantRequestBudget
	if slices.ContainsFunc(reasons, func(r api.CustomerUpgradeReason) bool {
		return r.Kind == api.CustomerUpgradeRequestsMinute || r.Kind == api.CustomerUpgradeRequestsDay
	}) {
		store, ok := s.Host.Store().(state.PlatformTenantRequestBudgetStore)
		if !ok {
			return nil, errors.New("platform tenant request budgets are unavailable")
		}
		if budget, err = store.GetPlatformTenantRequestBudget(ctx, accountID, tenantID); err != nil {
			return nil, err
		}
	}
	if p := view.suggest(reasons, budget); p != nil {
		return &api.CustomerUpgradePlan{PlanID: p.ID, Name: p.Name}, nil
	}
	return nil, nil
}

func (v selfServe) suggest(reasons []api.CustomerUpgradeReason, budget state.PlatformTenantRequestBudget) *state.PlatformTenantPlan {
	reasons = slices.DeleteFunc(slices.Clone(reasons), func(r api.CustomerUpgradeReason) bool { return r.Kind == api.CustomerUpgradeSpendCap })
	if len(reasons) == 0 {
		return nil
	}
	for i := range v.offered { // smallest first
		p := &v.offered[i]
		if v.current != nil && *p.SelfServeRank <= *v.current.SelfServeRank {
			continue
		}
		if !slices.ContainsFunc(reasons, func(r api.CustomerUpgradeReason) bool { return !v.allows(p, r, budget) }) {
			return p
		}
	}
	return nil
}

// allows reports whether p lifts the limit behind r. A plan that leaves a
// limit alone does not lift it, and an AI limit the current plan does not
// set is not lifted by another plan's.
func (v selfServe) allows(p *state.PlatformTenantPlan, r api.CustomerUpgradeReason, budget state.PlatformTenantRequestBudget) bool {
	switch r.Kind {
	case api.CustomerUpgradeFeature:
		return planIncludes(*p, []string{r.Feature})
	case api.CustomerUpgradeRequestsMinute:
		return raisesBudget(p.MaxRequestsPerMinute, budget.MaxRequestsPerMinute)
	case api.CustomerUpgradeRequestsDay:
		return raisesBudget(p.MaxRequestsPerDay, budget.MaxRequestsPerDay)
	case api.CustomerUpgradeAITokens:
		return v.current != nil && raises(p.AICustomerDailyTokenLimit, v.current.AICustomerDailyTokenLimit)
	case api.CustomerUpgradeAICost:
		return v.current != nil && raises(p.AICustomerDailyCostLimitMillicents, v.current.AICustomerDailyCostLimitMillicents)
	}
	return false
}

// raisesBudget: 0 is unlimited. A tenant that is unlimited now needs no plan
// that limits it again.
func raisesBudget(plan *int64, now int64) bool {
	return plan != nil && (*plan == 0 || now > 0 && *plan > now)
}

func raises(plan, now *int64) bool { return plan != nil && now != nil && *plan > *now }
