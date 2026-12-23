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

type retentionCohortRefreshStore struct {
	MemStore *state.MemStore
	refresh  func() error
}

func (s retentionCohortRefreshStore) AnalyticsEntriesFromLiveCohorts(ctx context.Context, match state.AnalyticsMatch, ids []string, max int) (map[string][]state.AnalyticsEntry, error) {
	entries, err := s.MemStore.AnalyticsEntriesFromLiveCohorts(ctx, match, ids, max)
	if err == nil {
		err = s.refresh()
	}
	return entries, err
}

func TestLiveCohortRetentionComparisonDrilldownAndSave(t *testing.T) {
	f := newFixture(t)
	shared, first := f.customer(t, "shared"), f.customer(t, "first")
	second, pending := f.customer(t, "second"), f.customer(t, "pending")
	const day = 24 * time.Hour
	f.track(t,
		f.ev(shared, "setup_completed", 5*day, nil), f.ev(first, "setup_completed", 5*day, nil),
		f.ev(second, "setup_completed", 5*day, nil), f.ev(pending, "setup_completed", 18*time.Hour, nil),
		f.ev(shared, "report_viewed", 4*day, nil), f.ev(shared, "report_viewed", 4*day-time.Minute, nil),
		f.ev(shared, "report_viewed", 3*day, nil), f.ev(first, "report_viewed", 3*day, nil),
		f.ev(second, "report_viewed", 4*day, nil), f.ev(pending, "report_viewed", time.Hour, nil),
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
	primary := create("scheduled-exporters", shared, first, pending)
	baseline := create("active-accounts", shared, second)
	query := insights.RetentionQuery{EnvironmentID: f.scope.EnvironmentID, Now: f.now, Range: f.week(), Request: api.InsightRetentionRequest{
		Start: api.InsightStepRequest{Event: "setup_completed"}, Return: api.InsightStepRequest{Event: "report_viewed"},
		Period: "day", Periods: 5, Cohort: primary.Key, ComparisonCohort: baseline.Key,
	}}
	report, err := insights.Retention(f.ctx, f.store, query)
	if err != nil || report.Comparison == nil {
		t.Fatalf("comparison = %+v, %v", report, err)
	}
	c := report.Comparison
	if c.PrimaryCohort.Key != primary.Key || c.BaselineCohort.Key != baseline.Key || !c.AsOf.Equal(f.now) ||
		c.Primary.Units != 3 || c.Baseline.Units != 2 || !slices.Equal(c.Primary.Eligible, []int64{2, 2, 2, 2}) ||
		!slices.Equal(c.Primary.Rates, []float64{0.5, 1, 0, 0}) || !slices.Equal(c.Baseline.Rates, []float64{1, 0.5, 0, 0}) {
		t.Fatalf("unexpected completed and pending periods: %+v", c)
	}
	for _, tc := range []struct {
		cohort  *api.InsightTrendCohort
		outcome string
		want    string
	}{
		{c.PrimaryCohort, "missed", first},
		{c.BaselineCohort, "returned", second},
	} {
		req := insights.RetentionAccountsRequest{Retention: query.Request, AsOf: &c.AsOf, Period: 1,
			Outcome: tc.outcome, CohortRefreshedAt: &tc.cohort.RefreshedAt}
		req.Retention.Cohort, req.Retention.ComparisonCohort = tc.cohort.Key, ""
		page, err := insights.RetentionAccounts(f.ctx, f.store, query.EnvironmentID, req, query.Range, f.now.Add(day))
		if err != nil || page.Eligible != 2 || !slices.ContainsFunc(page.Accounts, func(row insights.RetentionAccount) bool { return row.CustomerID == tc.want }) ||
			slices.ContainsFunc(page.Accounts, func(row insights.RetentionAccount) bool { return row.CustomerID == pending }) {
			t.Errorf("%s %s accounts = %+v, %v", tc.cohort.Key, tc.outcome, page, err)
		}
	}
	invalid := query
	invalid.Request.ComparisonCohort = primary.Key
	if _, err := insights.Retention(f.ctx, f.store, invalid); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("duplicate cohorts = %v", err)
	}
	saved := f.saved(t, api.SavedInsightRequest{Key: "live-retention", Kind: "retention", Retention: &query.Request, RangeDays: 7})
	var csv strings.Builder
	if err := api.WriteSavedInsightCSV(&csv, api.SavedInsightResult{Retention: &report}); err != nil ||
		!strings.Contains(csv.String(), "scheduled-exporters,,1,2,1,0.5") || !strings.Contains(csv.String(), "active-accounts,,1,2,2,1") {
		t.Fatalf("CSV = %q, %v", csv.String(), err)
	}
	store := retentionCohortRefreshStore{MemStore: f.store, refresh: func() error {
		return f.store.ReplaceAnalyticsCohortMembers(f.ctx, baseline, nil, false, baseline.RefreshRequestedAt.Add(2*time.Minute))
	}}
	if _, err := insights.Retention(f.ctx, statetest.NewMem(store), query); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("changed membership during comparison = %v", err)
	}
	stale := insights.RetentionAccountsRequest{Retention: query.Request, Period: 1, Outcome: "returned", CohortRefreshedAt: &c.BaselineCohort.RefreshedAt}
	stale.Retention.Cohort, stale.Retention.ComparisonCohort = baseline.Key, ""
	if _, err := insights.RetentionAccounts(f.ctx, f.store, query.EnvironmentID, stale, query.Range, f.now); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("stale cohort drill-down = %v", err)
	}
	rerun, err := insights.RunSaved(f.ctx, f.store, saved, 30, f.now)
	if err != nil || rerun.Retention == nil || rerun.Retention.Comparison == nil || rerun.Retention.Comparison.Baseline.Units != 0 ||
		rerun.Retention.Comparison.BaselineCohort.Members != 0 || rerun.Value == nil || *rerun.Value != 0.5 {
		t.Fatalf("reopened saved comparison = %+v, %v", rerun, err)
	}
}
