package api

import (
	"encoding/json"
	"testing"
)

// TestPlanUpgradeIsLowestAdmittingPlan checks every plan and every limit
// boundary of the refusals ADR-20261225143614 slice 1 covers: the offered plan
// admits the request, and no lower plan above the current one does.
func TestPlanUpgradeIsLowestAdmittingPlan(t *testing.T) {
	kinds := map[string]struct {
		limit   func(Limits) int
		problem func(Limits, int) *Problem
		// extra is what the refused request needs beyond the observed value.
		extra int
	}{
		"apps": {func(l Limits) int { return l.DeployedApps }, ErrPlanLimitApps, 1},
		"ram":  {func(l Limits) int { return l.RAMMB }, ErrPlanLimitRAM, 0},
		"crons per app": {func(l Limits) int { return l.CronLimitPerApp }, func(l Limits, n int) *Problem {
			return ErrPlanCronQuota(l.Plan, PlanQuotaScopeApp, l.CronLimitPerApp, n)
		}, 1},
		"crons per account": {func(l Limits) int { return l.CronLimitPerAccount }, func(l Limits, n int) *Problem {
			return ErrPlanCronQuota(l.Plan, PlanQuotaScopeAccount, l.CronLimitPerAccount, n)
		}, 1},
		"cron set per app": {func(l Limits) int { return l.CronLimitPerApp }, func(l Limits, n int) *Problem {
			return ErrPlanCronTotal(l.Plan, PlanQuotaScopeApp, l.CronLimitPerApp, n)
		}, 0},
		"cron set per account": {func(l Limits) int { return l.CronLimitPerAccount }, func(l Limits, n int) *Problem {
			return ErrPlanCronTotal(l.Plan, PlanQuotaScopeAccount, l.CronLimitPerAccount, n)
		}, 0},
	}
	for name, kind := range kinds {
		t.Run(name, func(t *testing.T) {
			for _, current := range planUpgradeOrder {
				limits := MustLimitsFor(current)
				for _, boundary := range planUpgradeOrder {
					for _, delta := range []int{-1, 0, 1} {
						observed := kind.limit(MustLimitsFor(boundary)) + delta
						needed := observed + kind.extra
						if needed <= kind.limit(limits) {
							continue // the current plan admits it: no refusal
						}
						checkLowestPlan(t, kind.problem(limits, observed).PlanUpgrade, current, needed, kind.limit)
					}
				}
			}
		})
	}
}

func checkLowestPlan(t *testing.T, got *PlanUpgrade, current Plan, needed int, limit func(Limits) int) {
	t.Helper()
	var want *Plan
	for _, plan := range planUpgradeOrder {
		if current.IsUpgradeTo(plan) && limit(MustLimitsFor(plan)) >= needed {
			want = &plan
			break
		}
	}
	switch {
	case want == nil && got != nil:
		t.Fatalf("from %s needing %d: offered %s, no plan admits it", current, needed, got.Plan)
	case want != nil && (got == nil || got.Plan != *want):
		t.Fatalf("from %s needing %d: offered %+v, want %s", current, needed, got, *want)
	}
	if got != nil && (got.MonthlyPriceCents*MillicentsPerCent != MustLimitsFor(got.Plan).PriceMillicents || got.MonthlyPriceCents <= 0 || got.Currency != "usd") {
		t.Fatalf("offer %+v does not carry the plan table's price", got)
	}
}

func TestPlanUpgradeCronFrequency(t *testing.T) {
	if got := ErrPlanCronTooFrequent(PlanFree, 1, 60).PlanUpgrade; got == nil || got.Plan != PlanHobby {
		t.Fatalf("offer = %+v, want hobby", got)
	}
	if got := ErrPlanCronTotal(PlanFree, CronQuotaScopeFrequency, 1, 60).PlanUpgrade; got == nil || got.Plan != PlanHobby {
		t.Fatalf("offer for a cron set = %+v, want hobby", got)
	}
}

func TestPlanUpgradeForOrganization(t *testing.T) {
	body, err := json.Marshal(ErrPlanLimitApps(MustLimitsFor(PlanFree), 1).ForOrganization("acme").PlanUpgrade)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"plan":"hobby","monthly_price_cents":1000,"currency":"usd","organization":"acme"}`; string(body) != want {
		t.Fatalf("plan_upgrade = %s, want %s", body, want)
	}
	if p := ErrPlanLimitApps(MustLimitsFor(PlanScale), 100).ForOrganization("acme"); p.PlanUpgrade != nil {
		t.Fatalf("a refusal no plan lifts got an offer: %+v", p.PlanUpgrade)
	}
}

func TestPlanUpgradeWire(t *testing.T) {
	body, err := json.Marshal(ErrPlanLimitApps(MustLimitsFor(PlanFree), 1).PlanUpgrade)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"plan":"hobby","monthly_price_cents":1000,"currency":"usd"}`; string(body) != want {
		t.Fatalf("plan_upgrade = %s, want %s", body, want)
	}
	p := ErrPlanLimitApps(MustLimitsFor(PlanFree), 1).WithoutPlanUpgrade()
	if p.PlanUpgrade != nil {
		t.Fatal("WithoutPlanUpgrade kept the offer")
	}
	if got := ErrPlanLimitApps(MustLimitsFor(PlanFree), 5).WithPlanUpgrade(PlanFree, PlanFitsApps(5)).PlanUpgrade; got == nil || got.Plan != PlanHobby {
		t.Fatalf("a projected total of 5 apps offers %+v, want hobby", got)
	}
}
