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

func TestTrendEventPairCountsAndSavesRatios(t *testing.T) {
	f := newFixture(t)
	a, b, outsider := f.customer(t, "a"), f.customer(t, "b"), f.customer(t, "outsider")
	const failed, attempted = "export_failed", "export_attempted"
	f.track(t,
		f.ev(a, failed, 2*time.Hour, nil), f.ev(a, failed, time.Hour, nil),
		f.ev(b, failed, 50*time.Hour, nil), f.ev(outsider, failed, time.Hour, nil), f.ev(b, failed, 0, nil),
		f.ev(a, attempted, 3*time.Hour, nil), f.ev(a, attempted, time.Hour, nil),
		f.ev(b, attempted, 2*time.Hour, nil), f.ev(b, attempted, time.Hour, nil),
	)
	cohort, err := f.store.CreateAnalyticsCohort(f.ctx, state.AnalyticsCohort{
		AccountID: f.scope.AccountID, EnvironmentID: f.scope.EnvironmentID, Key: "exporters",
	}, api.AnalyticsCohortsMaxPerEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, []string{a, b}, false, cohort.RefreshRequestedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	req := api.InsightTrendEventPairRequest{Event: failed, ComparisonEvent: attempted, Interval: "week", Cohort: cohort.Key}
	got, err := insights.CompareTrendEvents(f.ctx, f.store, f.scope.EnvironmentID, req, f.week())
	if err != nil || len(got.Primary.Points) != 2 || len(got.Comparison.Points) != 1 || got.Primary.Event != failed || got.Comparison.Event != attempted {
		t.Fatalf("event comparison = %+v, %v", got, err)
	}
	first, other := got.Primary.Points[1], got.Comparison.Points[0]
	if first.Events != 2 || first.Units != 1 || other.Events != 4 || other.Units != 2 ||
		!first.Start.Equal(other.Start) || first.Start.Weekday() != time.Monday ||
		!got.Primary.From.Equal(got.Comparison.From) || !got.Primary.Until.Equal(f.now) || !got.Comparison.Until.Equal(f.now) {
		t.Fatalf("unexpected aligned series: %+v and %+v", got.Primary, got.Comparison)
	}
	for _, series := range []api.InsightEventSeries{got.Primary, got.Comparison} {
		page, err := insights.EventAccounts(f.ctx, f.store, f.scope.EnvironmentID, api.InsightEventAccountsRequest{
			Event: series.Event, From: other.Start, Until: series.Until, Cohort: series.Cohort.Key, CohortRefreshedAt: &series.Cohort.RefreshedAt,
		}, insights.Range{From: other.Start, Until: series.Until})
		last := series.Points[len(series.Points)-1]
		if err != nil || page.Events != last.Events || page.Total != last.Units {
			t.Errorf("accounts for %s = %+v, %v", series.Event, page, err)
		}
	}
	savedReq := api.SavedInsightRequest{Key: "export-failure-rate", Kind: "events", RangeDays: 7,
		Events: &api.InsightEventsQuery{Event: failed, Interval: "week", Trend: &api.InsightTrendSettings{
			Metric: "event_ratio", ComparisonEvent: attempted, Cohort: cohort.Key,
		}},
	}
	saved := f.saved(t, savedReq)
	out, err := insights.RunSaved(f.ctx, f.store, saved, 30, f.now)
	if err != nil || out.Value == nil || *out.Value != 0.75 || out.ComparisonEvents == nil || out.ComparisonEvents.Event != attempted {
		t.Fatalf("saved weighted ratio = %+v, %v", out, err)
	}
	var csv strings.Builder
	if err := api.WriteSavedInsightCSV(&csv, out); err != nil || !strings.Contains(csv.String(), ",export_failed,2,1,") || !strings.Contains(csv.String(), ",export_attempted,4,2,") {
		t.Fatalf("comparison CSV = %q, %v", csv.String(), err)
	}
	savedReq.Key, savedReq.Events.Trend.ComparisonEvent = "no-attempts", "missing_attempts"
	saved = f.saved(t, savedReq)
	out, err = insights.RunSaved(f.ctx, f.store, saved, 30, f.now)
	if err != nil || out.Value != nil || out.ComparisonEvents == nil || len(out.ComparisonEvents.Points) != 0 {
		t.Fatalf("zero denominator ratio = %+v, %v", out, err)
	}
	req.ComparisonEvent = req.Event
	if _, err := insights.CompareTrendEvents(f.ctx, f.store, f.scope.EnvironmentID, req, f.week()); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("duplicate events = %v", err)
	}
}
