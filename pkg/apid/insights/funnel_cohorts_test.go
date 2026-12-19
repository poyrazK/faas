package insights_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type funnelCohortRefreshStore struct {
	MemStore *state.MemStore
	refresh  func() error
}

func (s funnelCohortRefreshStore) AnalyticsEntriesFromLiveCohorts(ctx context.Context, match state.AnalyticsMatch, ids []string, max int) (map[string][]state.AnalyticsEntry, error) {
	entries, err := s.MemStore.AnalyticsEntriesFromLiveCohorts(ctx, match, ids, max)
	if err == nil {
		err = s.refresh()
	}
	return entries, err
}

func TestFunnelLiveCohortComparisonAndDrilldown(t *testing.T) {
	f := newFixture(t)
	first, shared := f.customer(t, "new"), f.customer(t, "shared")
	other, excluded := f.customer(t, "established"), f.customer(t, "excluded")
	hour := time.Hour
	f.track(t,
		f.ev(first, "export_started", 4*hour, nil), f.ev(first, "export_configured", 0, nil),
		f.ev(shared, "export_started", 5*hour, nil), f.ev(shared, "export_started", 4*hour, nil),
		f.ev(shared, "export_configured", 3*hour, nil), f.ev(shared, "export_completed", 2*hour, nil),
		f.ev(other, "export_started", 5*hour, nil), f.ev(other, "export_configured", 2*hour, nil),
		f.ev(excluded, "export_started", 4*hour, nil), f.ev(excluded, "export_configured", 3*hour, nil),
	)
	create := func(key string, accounts ...string) state.AnalyticsCohort {
		t.Helper()
		cohort, err := f.store.CreateAnalyticsCohort(f.ctx, state.AnalyticsCohort{
			AccountID: f.scope.AccountID, EnvironmentID: f.scope.EnvironmentID, Key: key,
		}, api.AnalyticsCohortsMaxPerEnvironment)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, accounts, false, cohort.RefreshRequestedAt.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		return cohort
	}
	primary := create("new-accounts", first, shared)
	comparison := create("established-accounts", other, shared)
	query := insights.FunnelQuery{EnvironmentID: f.scope.EnvironmentID, Range: f.week(), Request: api.InsightFunnelRequest{
		Steps:  []api.InsightStepRequest{{Event: "export_started"}, {Event: "export_configured"}, {Event: "export_completed"}},
		Window: "24h", Cohort: primary.Key, ComparisonCohort: comparison.Key,
	}}
	result, err := insights.Funnel(f.ctx, f.store, query)
	if err != nil || result.Cohort == nil || result.Comparison == nil {
		t.Fatalf("comparison = %+v, %v", result, err)
	}
	units := func(steps []api.InsightFunnelStep) []int64 {
		out := make([]int64, 0, len(steps))
		for _, step := range steps {
			out = append(out, step.Units)
		}
		return out
	}
	if !slices.Equal(units(result.Steps), []int64{2, 1, 1}) || !slices.Equal(units(result.Comparison.Steps), []int64{2, 2, 1}) ||
		result.Steps[1].ConversionFromPrev != 0.5 || result.Comparison.Steps[1].ConversionFromPrev != 1 ||
		result.Comparison.Steps[2].ConversionFromPrev != 0.5 || !result.Until.Equal(f.now) {
		t.Fatalf("unexpected steps: %+v and %+v", result.Steps, result.Comparison.Steps)
	}
	primaryTiming, otherTiming := result.Steps[1].Timing, result.Comparison.Steps[1].Timing
	if primaryTiming == nil || primaryTiming.Samples != 1 || primaryTiming.P50MS != 7_200_000 || primaryTiming.P90MS != 7_200_000 ||
		otherTiming == nil || otherTiming.Samples != 2 || otherTiming.P50MS != 9_000_000 || otherTiming.P90MS != 10_800_000 {
		t.Fatalf("cohort timings = %+v and %+v", primaryTiming, otherTiming)
	}
	for _, tc := range []struct {
		cohort  api.InsightTrendCohort
		step    int
		outcome string
		account string
	}{
		{*result.Cohort, 1, "missing_next", first},
		{result.Comparison.Cohort, 2, "missing_next", other},
		{*result.Cohort, 3, "reached", shared},
		{result.Comparison.Cohort, 3, "reached", shared},
	} {
		req := insights.FunnelAccountsRequest{Funnel: query.Request, Step: tc.step, Outcome: tc.outcome, CohortRefreshedAt: &tc.cohort.RefreshedAt}
		req.Funnel.Cohort, req.Funnel.ComparisonCohort = tc.cohort.Key, ""
		page, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, req, query.Range, f.now.Add(time.Hour))
		if err != nil || page.Total != 1 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != tc.account || !page.AsOf.Equal(f.now) {
			t.Errorf("%s %s step %d = %+v, %v", tc.cohort.Key, tc.outcome, tc.step, page, err)
		}
	}
	bad := query
	bad.Request.ComparisonCohort = primary.Key
	if _, err := insights.Funnel(f.ctx, f.store, bad); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("duplicate cohorts = %v", err)
	}

	store := funnelCohortRefreshStore{MemStore: f.store, refresh: func() error {
		return f.store.ReplaceAnalyticsCohortMembers(f.ctx, comparison, nil, false, comparison.RefreshRequestedAt.Add(2*time.Minute))
	}}
	if _, err := insights.Funnel(f.ctx, statetest.NewMem(store), query); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("changed membership during comparison = %v", err)
	}
	stale := insights.FunnelAccountsRequest{Funnel: query.Request, Step: 1, Outcome: "reached", CohortRefreshedAt: &result.Comparison.Cohort.RefreshedAt}
	stale.Funnel.Cohort, stale.Funnel.ComparisonCohort = comparison.Key, ""
	if _, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, stale, query.Range, f.now); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("stale cohort drill-down = %v", err)
	}
	saved := f.saved(t, api.SavedInsightRequest{Key: "cohort-exports", Kind: "funnel", Funnel: &query.Request, RangeDays: 7})
	run, err := insights.RunSaved(f.ctx, f.store, saved, 30, f.now)
	if err != nil || run.Funnel == nil || run.Funnel.Comparison == nil || run.Funnel.Comparison.Cohort.Members != 0 ||
		!slices.Equal(units(run.Funnel.Comparison.Steps), []int64{0, 0, 0}) || run.Value == nil || *run.Value != 0.5 {
		t.Fatalf("saved funnel = %+v, %v", run, err)
	}
	var csv strings.Builder
	if err := api.WriteSavedInsightCSV(&csv, api.SavedInsightResult{Funnel: &result}); err != nil ||
		!strings.Contains(csv.String(), "new-accounts,2,export_configured,1,0.5,0.5") ||
		!strings.Contains(csv.String(), "established-accounts,2,export_configured,2,1,1") {
		t.Fatalf("CSV = %q, %v", csv.String(), err)
	}
}
