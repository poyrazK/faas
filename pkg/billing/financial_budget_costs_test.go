package billing

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/state"
)

type combinedTestStore struct {
	*visibilityTestStore
	usage   []state.FinancialDatabaseUsage
	through time.Time
	spend   []state.FinancialModelSpend
	charged int64
	reads   int
}

func (s *combinedTestStore) FinancialDatabaseUsage(context.Context, string, time.Time, time.Time) ([]state.FinancialDatabaseUsage, time.Time, error) {
	s.reads++
	return s.usage, s.through, nil
}

func (s *combinedTestStore) FinancialModelSpend(context.Context, string, time.Time, time.Time) ([]state.FinancialModelSpend, error) {
	s.reads++
	return s.spend, nil
}

func (s *combinedTestStore) LiveManagedPostgresMillicents(context.Context, string, time.Time) (int64, int64, error) {
	return s.charged, 999, nil
}

// adr: 20270101150000 — one budget adds databases and both kinds of model
// spend, splits them by meter, projects them, and leaves cost reports alone.
func TestCombinedBudgetEvaluation(t *testing.T) {
	start := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	now := start.Add(10 * 24 * time.Hour)
	a := financial.Attribution{AppID: "a", ProjectID: "p"}
	b := financial.Attribution{AppID: "b", ProjectID: "p"}
	store := &combinedTestStore{visibilityTestStore: &visibilityTestStore{MemStore: state.NewMemStore(), retained: start, timeNow: now}}
	acct, err := store.CreateAccount(t.Context(), "combined@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	// Two compute-unit hours on a shared database, one on a's own.
	const hour int64 = api.ManagedPostgresOverageMillicentsPerComputeUnitHour
	store.usage = []state.FinancialDatabaseUsage{
		{DatabaseID: "1", ComputeUnitSeconds: 7200, Users: []financial.Attribution{a, b}},
		{DatabaseID: "2", ComputeUnitSeconds: 3600, Users: []financial.Attribution{a}},
	}
	store.charged = 1000
	store.spend = []state.FinancialModelSpend{
		{Supplied: true, Attribution: a, Millicents: 50},
		{Attribution: a, Millicents: 400},
		{Attribution: b, Millicents: 600},
		{Millicents: 5},
	}
	spec := func(scope financial.BudgetScope, basis string, meters ...string) financial.BudgetSpec {
		return financial.BudgetSpec{Name: "x", Scope: scope, Currency: "USD", Meters: meters, Basis: basis, LimitMillicents: 1, NotifyMillicents: []int64{}, Mode: "monitored", Action: "notify", ResumeRule: "next_period", Enabled: true}
	}
	evaluate := func(p financial.BudgetSpec) financial.BudgetEvaluation {
		t.Helper()
		report, err := ReadFinancialBudgetCosts(t.Context(), store, acct.ID, []financial.BudgetSpec{p}, start, now)
		if err != nil {
			t.Fatal(err)
		}
		if report.KnownUsageMillicents != 0 {
			t.Fatalf("budget-only meters reached the usage total: %d", report.KnownUsageMillicents)
		}
		e, err := EvaluateFinancialBudget(report, p, now)
		if err != nil || e.KnownMillicents == nil {
			t.Fatalf("evaluate: %+v %v", e, err)
		}
		return e
	}
	account, appA, appB := financial.BudgetScope{Kind: "account"}, financial.BudgetScope{Kind: "app", ID: "a"}, financial.BudgetScope{Kind: "app", ID: "b"}
	pg, models, provider := financial.MeterManagedPostgres, financial.MeterModels, financial.MeterProviderModels
	for name, tc := range map[string]struct {
		spec financial.BudgetSpec
		want int64
	}{
		"account gross":              {spec(account, "gross_usage", pg), 3 * hour},
		"account net is the charge":  {spec(account, "net_usage", pg), 1000},
		"shared database in full":    {spec(appB, "gross_usage", pg), 2 * hour},
		"own and shared":             {spec(appA, "net_usage", pg), 1000},
		"gregale models only":        {spec(account, "net_usage", models), 50},
		"provider models only":       {spec(account, "net_usage", provider), 1005},
		"app without provider spend": {spec(appA, "net_usage", pg, models), 1050},
		"app with everything":        {spec(appA, "net_usage", pg, models, provider), 1450},
	} {
		if got := evaluate(tc.spec); *got.KnownMillicents != tc.want || !got.Fresh {
			t.Errorf("%s: %d fresh=%v %v, want %d", name, *got.KnownMillicents, got.Fresh, got.Reasons, tc.want)
		}
	}

	e := evaluate(spec(account, "net_usage", pg, models, provider))
	if want := []financial.BudgetMeterAmount{{Meter: pg, KnownMillicents: 1000}, {Meter: models, KnownMillicents: 50}, {Meter: provider, KnownMillicents: 1005}}; !slices.Equal(e.Meters, want) {
		t.Errorf("split: %+v", e.Meters)
	}
	// Ten of 31 days: 1000, 50 and 1005 scale by 3.1, each rounded down.
	if e.ProjectedMillicents == nil || *e.ProjectedMillicents != 3100+155+3115 {
		t.Errorf("projection: %v %s", e.ProjectedMillicents, e.ProjectionReason)
	}
	if e := evaluate(spec(appA, "net_usage", provider)); e.CoverageComplete || !slices.Contains(e.Reasons, provider+":missing_scope_attribution") {
		t.Errorf("calls with no app must leave an app budget partial: %+v", e)
	}

	store.through = now.Add(-api.FinancialManagedPostgresUsageFreshness - time.Minute)
	if e := evaluate(spec(account, "net_usage", pg)); e.Fresh || e.ProjectedMillicents != nil {
		t.Errorf("late provider reports must be stale: %+v", e)
	}
	store.through = now.Add(-2 * time.Hour)
	if e := evaluate(spec(account, "net_usage", pg)); !e.Fresh {
		t.Errorf("normal provider lag must stay fresh: %+v", e)
	}

	store.reads = 0
	evaluate(spec(account, "net_usage", "compute"))
	if store.reads != 0 {
		t.Error("a compute budget read the combined meters")
	}
}
