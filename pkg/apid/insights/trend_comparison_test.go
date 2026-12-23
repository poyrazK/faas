package insights_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

type trendComparisonRefreshStore struct {
	MemStore *state.MemStore
	refresh  func() error
}

// accountsRefreshStore refreshes a cohort right after counting its accounts.
type accountsRefreshStore struct {
	MemStore *state.MemStore
	refresh  func() error
}

func (s accountsRefreshStore) AnalyticsEventAccountCount(ctx context.Context, match state.AnalyticsMatch, key string, values []string) (int64, error) {
	n, err := s.MemStore.AnalyticsEventAccountCount(ctx, match, key, values)
	if err == nil {
		err = s.refresh()
	}
	return n, err
}

func (s trendComparisonRefreshStore) CompareAnalyticsTrendCohorts(ctx context.Context, q state.AnalyticsSeriesQuery, primary, other string) (map[string][]state.AnalyticsSeriesRow, error) {
	rows, err := s.MemStore.CompareAnalyticsTrendCohorts(ctx, q, primary, other)
	if err == nil {
		err = s.refresh()
	}
	return rows, err
}

func TestTrendCohortComparisonCountsBothCohortsAndReopensSavedReport(t *testing.T) {
	f := newFixture(t)
	a, shared := f.customer(t, "a"), f.customer(t, "shared")
	b, inactive := f.customer(t, "b"), f.customer(t, "inactive")
	event := "scheduled_export_enabled"
	f.track(t,
		f.ev(a, event, time.Hour, nil), f.ev(shared, event, time.Hour, nil),
		f.ev(shared, event, 2*time.Hour, nil), f.ev(b, event, time.Hour, nil),
		f.ev(b, event, 0, nil), // The shared window ends before this event.
	)
	create := func(key string, members []string) state.AnalyticsCohort {
		t.Helper()
		cohort, err := f.store.CreateAnalyticsCohort(f.ctx, state.AnalyticsCohort{
			AccountID: f.scope.AccountID, EnvironmentID: f.scope.EnvironmentID, Key: key,
		}, api.AnalyticsCohortsMaxPerEnvironment)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, members, false, cohort.RefreshRequestedAt.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		return cohort
	}
	first := create("frequent-exporters", []string{a, shared, inactive})
	other := create("occasional-exporters", []string{b, shared})
	rng := f.week()
	req := api.InsightTrendComparisonRequest{Event: event, Interval: "week", Cohort: first.Key, ComparisonCohort: other.Key}
	got, err := insights.CompareEventTrendCohorts(f.ctx, f.store, f.scope.EnvironmentID, req, rng)
	if err != nil {
		t.Fatal(err)
	}
	if got.Primary.Cohort.Members != 3 || got.Comparison.Cohort.Members != 2 ||
		len(got.Primary.Points) != 1 || len(got.Comparison.Points) != 1 ||
		got.Primary.Points[0].Events != 3 || got.Primary.Points[0].Units != 2 ||
		got.Comparison.Points[0].Events != 3 || got.Comparison.Points[0].Units != 2 ||
		!got.Primary.Points[0].Start.Equal(got.Comparison.Points[0].Start) ||
		got.Primary.Points[0].Start.Weekday() != time.Monday ||
		!got.Primary.From.Equal(rng.From) || !got.Comparison.From.Equal(rng.From) ||
		!got.Primary.Until.Equal(rng.Until) || !got.Comparison.Until.Equal(rng.Until) {
		t.Fatalf("unexpected paired trend: %+v", got)
	}

	for _, side := range []api.InsightEventSeries{got.Primary, got.Comparison} {
		page, err := insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, api.InsightEventAccountsRequest{
			Event: event, From: side.From, Until: side.Until, Cohort: side.Cohort.Key, CohortRefreshedAt: &side.Cohort.RefreshedAt,
		}, rng)
		if err != nil || page.Total != 2 || page.Events != 3 {
			t.Fatalf("accounts for %s = %+v, %v", side.Cohort.Key, page, err)
		}
	}

	req.ComparisonCohort = first.Key
	if _, err := insights.CompareEventTrendCohorts(f.ctx, f.store, f.scope.EnvironmentID, req, rng); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("duplicate cohorts = %v", err)
	}
	req.ComparisonCohort = other.Key
	store := trendComparisonRefreshStore{MemStore: f.store, refresh: func() error {
		return f.store.ReplaceAnalyticsCohortMembers(f.ctx, other, nil, false, other.RefreshRequestedAt.Add(2*time.Minute))
	}}
	if _, err := insights.CompareEventTrendCohorts(f.ctx, statetest.NewMem(store), f.scope.EnvironmentID, req, rng); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("comparison with changed membership = %v", err)
	}

	saved := f.saved(t, api.SavedInsightRequest{
		Key: "cohort-trend", Kind: "events", RangeDays: 7,
		Events: &api.InsightEventsQuery{Event: event, Interval: "week", Trend: &api.InsightTrendSettings{
			Metric: "cohort_percent", Cohort: first.Key, ComparisonCohort: other.Key,
		}},
	})
	result, err := insights.RunSaved(f.ctx, f.store, saved, 30, f.now)
	if err != nil || result.Events == nil || result.ComparisonEvents == nil ||
		result.ComparisonEvents.Cohort.Members != 0 || len(result.ComparisonEvents.Points) != 0 ||
		len(result.Events.Points) != 1 || result.Value == nil || *result.Value != 2.0/3 {
		t.Fatalf("reopened comparison did not use current membership: %+v, %v", result, err)
	}
	// A refresh while the accounts are counted must not mix two memberships.
	refreshing := accountsRefreshStore{MemStore: f.store, refresh: func() error {
		return f.store.ReplaceAnalyticsCohortMembers(f.ctx, first, []string{a}, false, first.RefreshRequestedAt.Add(3*time.Minute))
	}}
	if _, err := insights.RunSaved(f.ctx, statetest.NewMem(refreshing), saved, 30, f.now); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("share of cohort across a refresh = %v", err)
	}
	result.ComparisonEvents = &got.Comparison
	var csv strings.Builder
	if err := api.WriteSavedInsightCSV(&csv, result); err != nil || !strings.Contains(csv.String(), ","+first.Key+",3,2,") ||
		!strings.Contains(csv.String(), ","+other.Key+",3,2,") {
		t.Fatalf("comparison CSV = %q, %v", csv.String(), err)
	}
}
