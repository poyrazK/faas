package financial

import "testing"

func combinedSpec(scope BudgetScope, basis string, meters ...string) BudgetSpec {
	return BudgetSpec{Name: "all", Scope: scope, Currency: "USD", Meters: meters, Basis: basis, LimitMillicents: 1000,
		NotifyMillicents: []int64{}, Mode: "monitored", Action: "notify", ResumeRule: "next_period", Enabled: true}
}

// adr: 20270101150000 — which budgets may select the combined meters.
func TestValidateCombinedMeters(t *testing.T) {
	app := BudgetScope{Kind: "app", ID: "a"}
	for name, tc := range map[string]struct {
		spec BudgetSpec
		ok   bool
	}{
		"every meter on the account": {combinedSpec(BudgetScope{Kind: "account"}, "net_usage", BudgetMeters...), true},
		"app":                        {combinedSpec(app, "gross_usage", "compute", MeterManagedPostgres, MeterModels, MeterProviderModels), true},
		"environment database":       {combinedSpec(BudgetScope{Kind: "environment", ID: "e"}, "net_usage", MeterManagedPostgres), true},
		"environment models":         {combinedSpec(BudgetScope{Kind: "environment", ID: "e"}, "net_usage", MeterModels), false},
		"job":                        {combinedSpec(BudgetScope{Kind: "job", ID: "j"}, "net_usage", MeterManagedPostgres), false},
		"unsorted":                   {combinedSpec(app, "net_usage", MeterModels, "compute"), false},
		"unknown":                    {combinedSpec(app, "net_usage", "gpu"), false},
	} {
		if err := ValidateBudget(tc.spec); (err == nil) != tc.ok {
			t.Errorf("%s: %v, want ok=%v", name, err, tc.ok)
		}
	}
	strict := combinedSpec(app, "gross_usage", MeterManagedPostgres)
	strict.Mode, strict.Action = "strict", "suspend_workloads"
	if ValidateBudget(strict) == nil {
		t.Error("strict budget accepted a meter nothing reserves")
	}
}

// adr: 20270101150000 — a shared database counts once and in full for every
// scope that uses it, and never for one that does not.
func TestBudgetAmountSharedResource(t *testing.T) {
	a := Attribution{AppID: "a", ProjectID: "p", EnvironmentID: "prod"}
	b := Attribution{AppID: "b", ProjectID: "p"}
	costs := []ContractCosts{{Meter: MeterManagedPostgres, Contracts: []MeterCost{{
		Price: Price{Meter: MeterManagedPostgres, Currency: "USD"},
		Allocations: []Allocation{
			{Shared: true, Users: []Attribution{a, b}, GrossMillicents: 700, NetMillicents: 70},
			{Shared: true, GrossMillicents: 30, NetMillicents: 3},
		}}}}}
	for name, tc := range map[string]struct {
		scope BudgetScope
		basis string
		want  int64
	}{
		"account":             {BudgetScope{Kind: "account"}, "gross_usage", 730},
		"account net":         {BudgetScope{Kind: "account"}, "net_usage", 73},
		"first app":           {BudgetScope{Kind: "app", ID: "a"}, "gross_usage", 700},
		"second app":          {BudgetScope{Kind: "app", ID: "b"}, "gross_usage", 700},
		"project counts once": {BudgetScope{Kind: "project", ID: "p"}, "gross_usage", 700},
		"environment":         {BudgetScope{Kind: "environment", ID: "prod"}, "net_usage", 70},
		"unrelated app":       {BudgetScope{Kind: "app", ID: "c"}, "gross_usage", 0},
	} {
		got, err := BudgetAmount(combinedSpec(tc.scope, tc.basis, MeterManagedPostgres), costs)
		if err != nil || got != tc.want {
			t.Errorf("%s: %d %v, want %d", name, got, err, tc.want)
		}
	}
	shared, unused := costs[0].Contracts[0].Allocations[0], costs[0].Contracts[0].Allocations[1]
	if !(BudgetScope{Kind: "app", ID: "c"}).CoverageKnown(unused) || !(BudgetScope{Kind: "project", ID: "p"}).CoverageKnown(shared) {
		t.Error("bindings are known, so app and project coverage must be too")
	}
	if (BudgetScope{Kind: "environment", ID: "prod"}).CoverageKnown(shared) {
		t.Error("a user with an unknown environment leaves environment coverage unknown")
	}
}

// adr: 20270101150000 slice 2 — pause_and_ask holds work with an app, a project
// or the account, monitored and without a drain.
func TestValidatePauseAndAsk(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*BudgetSpec)
		ok     bool
	}{
		"account":     {func(*BudgetSpec) {}, true},
		"project":     {func(p *BudgetSpec) { p.Scope = BudgetScope{Kind: "project", ID: "p"} }, true},
		"app":         {func(p *BudgetSpec) { p.Scope = BudgetScope{Kind: "app", ID: "a"} }, true},
		"environment": {func(p *BudgetSpec) { p.Scope = BudgetScope{Kind: "environment", ID: "e"} }, false},
		"job":         {func(p *BudgetSpec) { p.Scope = BudgetScope{Kind: "job", ID: "j"} }, false},
		"drain":       {func(p *BudgetSpec) { p.DrainSeconds = 30 }, false},
		"strict":      {func(p *BudgetSpec) { p.Mode = "strict" }, false},
	} {
		p := combinedSpec(BudgetScope{Kind: "account"}, "gross_usage", "compute")
		p.Action = ActionPauseAndAsk
		tc.change(&p)
		if err := ValidateBudget(p); (err == nil) != tc.ok {
			t.Errorf("%s: %v, want ok=%v", name, err, tc.ok)
		}
		if tc.ok && (!Monitored(p) || !PausesWork(p) || PreviewStopping(p) || !CombinedBudget(p)) {
			t.Errorf("%s: wrong class", name)
		}
	}
}
