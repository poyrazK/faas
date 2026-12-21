package insights_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestLiveCohortFiltersTrendBreakdownsAndAccounts(t *testing.T) {
	f := newFixture(t)
	a, b := f.customer(t, "frequent"), f.customer(t, "occasional")
	event := "scheduled_export_used"
	one := f.ev(a, event, time.Hour, nil)
	one.Properties = map[string]string{"format": "csv"}
	two := f.ev(a, event, 2*time.Hour, nil)
	two.Properties = one.Properties
	outside := f.ev(b, event, 3*time.Hour, nil)
	outside.Properties = map[string]string{"format": "pdf", "other": "only-outside"}
	f.track(t, one, two, outside)

	cohort, err := f.store.CreateAnalyticsCohort(f.ctx, state.AnalyticsCohort{
		AccountID: f.scope.AccountID, EnvironmentID: f.scope.EnvironmentID, Key: "frequent-exporters",
		Definition: state.AnalyticsCohortDefinition{Kind: state.CohortDid, Event: "export_completed", WithinDays: 28, MinCount: 3},
	}, api.AnalyticsCohortsMaxPerEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	query := insights.SeriesQuery{EnvironmentID: f.scope.EnvironmentID, Event: event, Interval: "week",
		Range: f.week(), Cohort: cohort.Key, IncludeProperties: true, Property: "format"}
	if _, err := insights.Series(f.ctx, f.store, query); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("a pending cohort must not report an empty trend: %v", err)
	}
	first := cohort.RefreshRequestedAt.Add(time.Minute)
	if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, []string{a}, true, first); err != nil {
		t.Fatal(err)
	}
	series, err := insights.Series(f.ctx, f.store, query)
	if err != nil {
		t.Fatal(err)
	}
	if series.Cohort == nil || !series.Cohort.RefreshedAt.Equal(first) || !series.Cohort.Truncated || series.Cohort.Members != 1 ||
		!slices.Equal(series.PropertyKeys, []string{"format"}) || len(series.Points) != 1 || series.Points[0].Events != 2 ||
		series.Points[0].Units != 1 || len(series.PropertySeries) != 1 || series.PropertySeries[0].Value != "csv" {
		t.Fatalf("unexpected cohort series: %+v", series)
	}

	accountsRequest := api.InsightEventAccountsRequest{
		Event: event, From: query.Range.From, Until: query.Range.Until, Cohort: cohort.Key, CohortRefreshedAt: &first,
	}
	page, err := insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, accountsRequest, query.Range)
	if err != nil || page.Total != 1 || page.Events != 2 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != a {
		t.Fatalf("cohort accounts = %+v, %v", page, err)
	}
	accountsRequest.Where = map[string]string{"format": "pdf"}
	page, err = insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, accountsRequest, query.Range)
	if err != nil || page.Total != 0 {
		t.Fatalf("out-of-cohort property accounts = %+v, %v", page, err)
	}
	second := first.Add(time.Hour)
	if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, []string{b}, false, second); err != nil {
		t.Fatal(err)
	}
	if _, err := insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, accountsRequest, query.Range); !errors.Is(err, insights.ErrTrendCohortChanged) {
		t.Fatalf("stale chart membership was accepted: %v", err)
	}
	saved := f.saved(t, api.SavedInsightRequest{
		Key: "cohort-trend", Kind: "events", RangeDays: 7,
		Events: &api.InsightEventsQuery{Event: event, Interval: "week", Trend: &api.InsightTrendSettings{Metric: "units", Cohort: cohort.Key}},
	})
	run, err := insights.RunSaved(f.ctx, f.store, saved, 30, f.now)
	if err != nil || run.Events == nil || run.Events.Cohort == nil ||
		!run.Events.Cohort.RefreshedAt.Equal(second) || len(run.Events.Points) != 1 || run.Events.Points[0].Events != 1 {
		t.Fatalf("saved trend did not use the refreshed cohort: %+v, %v", run, err)
	}
}
