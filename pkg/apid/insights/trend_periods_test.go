package insights_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestTrendPeriodsCompareCompleteWindowsAndSavedRatio(t *testing.T) {
	f := newFixture(t)
	account, outsider := f.customer(t, "exporter"), f.customer(t, "other")
	const failed, attempted = "export_failed", "export_attempted"
	const day = 24 * time.Hour
	end := f.now.Truncate(day)
	currentStart, previousStart := end.Add(-2*day), end.Add(-4*day)
	filter := map[string]string{"format": "csv", "source": "api"}
	at := func(customer, event string, when time.Time, properties ...map[string]string) state.FlagConversionEvent {
		item := f.ev(customer, event, f.now.Sub(when), nil)
		item.Properties = filter
		if len(properties) > 0 {
			item.Properties = properties[0]
		}
		return item
	}
	f.track(t,
		at(account, failed, previousStart.Add(-time.Second)), at(account, failed, previousStart),
		at(account, attempted, previousStart), at(account, failed, currentStart),
		at(account, attempted, currentStart), at(account, attempted, currentStart.Add(day)),
		at(outsider, failed, currentStart), at(account, failed, end),
		at(account, failed, previousStart, map[string]string{"format": "CSV", "source": "api"}),
		at(account, attempted, previousStart, map[string]string{"format": "csv", "source": "web"}),
		at(account, failed, currentStart, nil),
		at(account, attempted, currentStart, map[string]string{"format": "csv"}),
	)
	cohort, err := f.store.CreateAnalyticsCohort(f.ctx, state.AnalyticsCohort{
		AccountID: f.scope.AccountID, EnvironmentID: f.scope.EnvironmentID, Key: "exporters",
	}, api.AnalyticsCohortsMaxPerEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, []string{account}, false, cohort.RefreshRequestedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	req := api.InsightTrendPeriodRequest{Event: failed, ComparisonEvent: attempted, Cohort: cohort.Key, RangeDays: 2, Where: filter}
	got, err := insights.CompareTrendPeriods(f.ctx, f.store, f.scope.EnvironmentID, req, 30, f.now)
	if err != nil || got.Buckets != 2 || got.RequestedBuckets != 2 || !got.Current.Events.From.Equal(currentStart) ||
		!got.Current.Events.Until.Equal(end) || !got.Previous.Events.From.Equal(previousStart) || !got.Previous.Events.Until.Equal(currentStart) {
		t.Fatalf("period windows = %+v, %v", got, err)
	}
	for _, side := range []api.InsightTrendPeriodSeries{got.Current, got.Previous} {
		if len(side.Events.Points) != 1 || side.Events.Points[0].Events != 1 || !side.Events.Points[0].Start.Equal(side.Events.From) ||
			side.ComparisonEvents == nil || !side.ComparisonEvents.From.Equal(side.Events.From) || !side.ComparisonEvents.Until.Equal(side.Events.Until) ||
			side.Events.Cohort == nil || side.Events.Cohort.Key != cohort.Key {
			t.Fatalf("incorrect period event attribution: %+v", side)
		}
		page, err := insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, api.InsightEventAccountsRequest{
			Event: side.Events.Event, Where: filter, Cohort: side.Events.Cohort.Key, CohortRefreshedAt: &side.Events.Cohort.RefreshedAt,
		}, insights.Range{From: side.Events.From, Until: side.Events.Until})
		if err != nil || page.Total != 1 || page.Events != 1 {
			t.Fatalf("filtered period accounts = %+v, %v", page, err)
		}
	}
	if len(got.Current.ComparisonEvents.Points) != 2 || len(got.Previous.ComparisonEvents.Points) != 1 ||
		got.Current.ComparisonEvents.Points[0].Events != 1 || got.Previous.ComparisonEvents.Points[0].Events != 1 {
		t.Fatalf("unexpected denominator points: %+v, %+v", got.Current, got.Previous)
	}
	req.ComparisonEvent = ""
	single, err := insights.CompareTrendPeriods(f.ctx, f.store, f.scope.EnvironmentID, req, 30, f.now)
	if err != nil || len(single.Current.Events.Points) != 1 || len(single.Previous.Events.Points) != 1 ||
		single.Current.Events.Points[0].Events != 1 || single.Previous.Events.Points[0].Events != 1 {
		t.Fatalf("filtered single-event periods = %+v, %v", single, err)
	}
	saved := f.saved(t, api.SavedInsightRequest{Key: "failure-rate-over-time", Kind: "events", RangeDays: 2,
		Events: &api.InsightEventsQuery{Event: failed, Where: filter, Trend: &api.InsightTrendSettings{
			Metric: "event_ratio", ComparePreviousPeriod: true, ComparisonEvent: attempted, Cohort: cohort.Key,
		}},
	})
	result, err := insights.RunSaved(f.ctx, f.store, saved, 30, f.now)
	if err != nil || result.Value == nil || *result.Value != 0.5 || result.PeriodComparison == nil || !result.Until.Equal(end) {
		t.Fatalf("saved rolling ratio = %+v, %v", result, err)
	}
	var csv strings.Builder
	if err := api.WriteSavedInsightCSV(&csv, result); err != nil ||
		!strings.Contains(csv.String(), "current,"+currentStart.Format(time.RFC3339)+",export_failed,1,1,") ||
		!strings.Contains(csv.String(), "previous,"+previousStart.Format(time.RFC3339)+",export_attempted,1,1,") {
		t.Fatalf("period comparison CSV = %q, %v", csv.String(), err)
	}
}

func TestTrendPeriodsShortenBothWeeklyWindows(t *testing.T) {
	f := newFixture(t)
	request := api.InsightTrendPeriodRequest{Event: "export_completed", Interval: "week", RangeDays: 28}
	got, err := insights.CompareTrendPeriods(f.ctx, f.store, f.scope.EnvironmentID, request, 30, f.now)
	if err != nil || got.RequestedBuckets != 4 || got.Buckets != 2 ||
		got.Current.Events.Until.Weekday() != time.Monday || got.Current.Events.Until.Hour() != 0 ||
		got.Current.Events.Until.Sub(got.Current.Events.From) != 14*24*time.Hour ||
		got.Previous.Events.Until.Sub(got.Previous.Events.From) != 14*24*time.Hour || !got.Previous.Events.Until.Equal(got.Current.Events.From) {
		t.Fatalf("shortened windows = %+v, %v", got, err)
	}
	if _, err := insights.CompareTrendPeriods(f.ctx, f.store, f.scope.EnvironmentID, request, 10, f.now); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("insufficient weekly history = %v", err)
	}
}
