package api

// PlanUpgrade names the lowest plan that lifts a plan refusal, with its list
// price before tax (ADR-20261225143614 §1). A refusal that no plan lifts
// carries none.
type PlanUpgrade struct {
	Plan              Plan   `json:"plan"`
	MonthlyPriceCents int64  `json:"monthly_price_cents"`
	Currency          string `json:"currency"`
	// Organization is the slug of the organization whose plan refused the
	// request; empty when it is the caller's personal account's. Upgrading the
	// other one does not lift the refusal.
	Organization string `json:"organization,omitempty"`
}

// planUpgradeOrder lists the plans from lowest to highest tier.
var planUpgradeOrder = [...]Plan{PlanFree, PlanHobby, PlanPro, PlanScale}

// PlanUpgradeFor returns the lowest plan above current whose limits admit the
// refused request, or nil when none does.
func PlanUpgradeFor(current Plan, admits func(Limits) bool) *PlanUpgrade {
	for _, plan := range planUpgradeOrder {
		if !current.IsUpgradeTo(plan) {
			continue
		}
		if limits, ok := LimitsFor(plan); ok && admits(limits) {
			return &PlanUpgrade{Plan: plan, MonthlyPriceCents: limits.PriceMillicents / MillicentsPerCent, Currency: BillingCurrencyLower}
		}
	}
	return nil
}

// WithPlanUpgrade attaches the lowest plan above current that admits the
// refused request. It replaces an offer a constructor attached, so a caller
// that knows the exact total can correct it.
func (p *Problem) WithPlanUpgrade(current Plan, admits func(Limits) bool) *Problem {
	p.PlanUpgrade = PlanUpgradeFor(current, admits)
	return p
}

// WithoutPlanUpgrade drops the offer: the refusal is about moving to a lower
// plan, or an upgrade does not answer it.
func (p *Problem) WithoutPlanUpgrade() *Problem {
	p.PlanUpgrade = nil
	return p
}

// ForOrganization makes the offer, when there is one, name the organization
// whose plan refused the request.
func (p *Problem) ForOrganization(slug string) *Problem {
	if p.PlanUpgrade != nil {
		offer := *p.PlanUpgrade
		offer.Organization = slug
		p.PlanUpgrade = &offer
	}
	return p
}

// PlanFitsApps reports whether a plan admits total deployed apps.
func PlanFitsApps(total int) func(Limits) bool {
	return func(l Limits) bool { return l.DeployedApps >= total }
}

// PlanFitsCrons reports whether a plan admits total crons in scope: one app's
// ("app") or the whole account's.
func PlanFitsCrons(scope string, total int) func(Limits) bool {
	return func(l Limits) bool {
		if scope == PlanQuotaScopeApp {
			return l.CronLimitPerApp >= total
		}
		return l.CronLimitPerAccount >= total
	}
}

func planFitsCronRate(runsPerHour int) func(Limits) bool {
	return func(l Limits) bool {
		return l.CronLimitPerApp > 0 && (l.CronMaxRunsPerHour == 0 || l.CronMaxRunsPerHour >= runsPerHour)
	}
}
