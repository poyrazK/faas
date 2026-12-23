package insights_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseDropOffUsesCapturedWindowsAndEntrySegment(t *testing.T) {
	f := newFixture(t)
	h := time.Hour
	activation := api.ProjectReleaseActivation{RecordedAt: f.now.Add(-72 * h)}
	beforeRetry, beforeLate := f.customer(t, "before-retry"), f.customer(t, "before-late")
	afterRetry, afterNone := f.customer(t, "after-retry"), f.customer(t, "after-none")
	converted, desktop, filtered := f.customer(t, "converted"), f.customer(t, "desktop"), f.customer(t, "filtered")
	event := func(account, name string, offset time.Duration, properties map[string]string) state.FlagConversionEvent {
		e := f.ev(account, name, f.now.Sub(activation.RecordedAt.Add(offset)), nil)
		e.Properties = properties
		return e
	}
	mobile := map[string]string{"device": "mobile", "source": "web"}
	f.track(t,
		event(beforeRetry, "start", -47*h, mobile), event(beforeRetry, "checkout", -46*h, nil),
		event(beforeRetry, "retry", -45*h, nil),
		event(beforeLate, "start", -47*h, mobile), event(beforeLate, "checkout", -46*h, nil),
		event(beforeLate, "retry", -22*h, nil), // Before the release, after this account's deadline.
		event(afterRetry, "start", h, mobile), event(afterRetry, "checkout", 2*h, nil),
		event(afterRetry, "retry", 3*h, nil),
		event(afterNone, "start", 3*h, mobile), event(afterNone, "checkout", 4*h, nil),
		event(converted, "start", 23*h, mobile), event(converted, "checkout", 24*h, nil),
		event(converted, "paid", 27*h, nil), // The entry period ended, but this account still converted.
		event(desktop, "start", 4*h, map[string]string{"device": "desktop", "source": "web"}),
		event(desktop, "checkout", 5*h, nil), event(desktop, "help", 6*h, nil),
		event(filtered, "start", 4*h, map[string]string{"device": "mobile", "source": "api"}),
		event(filtered, "checkout", 5*h, nil), event(filtered, "browse", 6*h, nil),
	)
	query := api.InsightFunnelRequest{Window: "24h", Steps: []api.InsightStepRequest{
		{Event: "start", Where: map[string]string{"source": "web"}}, {Event: "checkout"}, {Event: "paid"},
	}}
	result, err := insights.CompareSavedFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation,
		api.InsightFunnelPeriodRequest{Funnel: query, RangeDays: 1, SegmentProperty: "device"}, 30, f.now)
	if err != nil {
		t.Fatal(err)
	}
	query.Window = "" // The effective duration is preserved in the evidence.
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{Kind: api.AnalyticsReviewFunnelReleaseComparison},
		Query:                         &query,
		ReleaseComparison:             &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: result, EvaluatedAt: f.now},
	}
	index := slices.IndexFunc(result.Comparison.Segments.Rows, func(row api.InsightFunnelPeriodSegment) bool {
		return row.Filter.Value != nil && *row.Filter.Value == "mobile"
	})
	if index < 0 {
		t.Fatal("the captured review is missing the mobile segment")
	}
	req := insights.ReleaseFunnelDropOffRequest{Step: 2, SegmentIndex: &index}
	paths, err := insights.CompareReleaseFunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, review, req, 30, f.now)
	want := []insights.FunnelDropOffPath{{Event: "", Accounts: 1}, {Event: "retry", Accounts: 1}}
	if err != nil || !slices.Equal(paths.Before.Paths, want) || !slices.Equal(paths.After.Paths, want) ||
		paths.Before.Total != 2 || paths.After.Total != 2 || paths.After.OpenWindows != 0 ||
		!paths.After.Until.Equal(result.Comparison.Current.Until) || !paths.Before.From.Equal(result.Comparison.Previous.From) {
		t.Fatalf("release drop-off paths: %+v, %v", paths, err)
	}
	pick := ""
	page, err := insights.ReleaseFunnelDropOffAccounts(f.ctx, f.store, f.scope.EnvironmentID, review,
		insights.ReleaseFunnelDropOffAccountsRequest{ReleaseFunnelDropOffRequest: req, Period: "before", Event: &pick}, 30, f.now)
	if err != nil || page.Total != 1 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != beforeLate ||
		page.Accounts[0].NextEvent != nil || !page.AsOf.Equal(activation.RecordedAt) {
		t.Fatalf("before no-event accounts: %+v, %v", page, err)
	}
	pick = "retry"
	page, err = insights.ReleaseFunnelDropOffAccounts(f.ctx, f.store, f.scope.EnvironmentID, review,
		insights.ReleaseFunnelDropOffAccountsRequest{ReleaseFunnelDropOffRequest: req, Period: "after", Event: &pick}, 30, f.now)
	if err != nil || page.Total != 1 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != afterRetry ||
		page.Accounts[0].NextEvent == nil || page.Accounts[0].NextEvent.Event != "retry" {
		t.Fatalf("after retry accounts: %+v, %v", page, err)
	}
	if _, err := insights.CompareReleaseFunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, review, req, 30, f.now.Add(28*24*h)); !errors.Is(err, insights.ErrArchived) {
		t.Fatalf("partial retained windows should fail: %v", err)
	}
	invalid := len(result.Comparison.Segments.Rows)
	if _, err := insights.CompareReleaseFunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, review, insights.ReleaseFunnelDropOffRequest{Step: 2, SegmentIndex: &invalid}, 30, f.now); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("a segment outside the captured review should fail: %v", err)
	}
}

func TestReleaseDropOffOtherBucketUsesBothPeriods(t *testing.T) {
	f := newFixture(t)
	h := time.Hour
	activation := api.ProjectReleaseActivation{RecordedAt: f.now.Add(-72 * h)}
	perPeriod := api.AnalyticsMaxBreakdownValues/2 + 1
	for i := range perPeriod {
		before := f.customer(t, fmt.Sprintf("before-%02d", i))
		after := f.customer(t, fmt.Sprintf("after-%02d", i))
		f.track(t,
			f.ev(before, "start", 110*h, nil), f.ev(before, fmt.Sprintf("a_path_%02d", i), 109*h, nil),
			f.ev(after, "start", 64*h, nil), f.ev(after, fmt.Sprintf("z_path_%02d", i), 63*h, nil),
		)
	}
	query := api.InsightFunnelRequest{Window: "24h", Steps: []api.InsightStepRequest{{Event: "start"}, {Event: "paid"}}}
	evidence, err := insights.CompareSavedFunnelRelease(f.ctx, f.store, f.scope.EnvironmentID, activation,
		api.InsightFunnelPeriodRequest{Funnel: query, RangeDays: 1}, 30, f.now)
	if err != nil {
		t.Fatal(err)
	}
	review := api.AnalyticsReleaseReview{
		AnalyticsReleaseReviewSummary: api.AnalyticsReleaseReviewSummary{Kind: api.AnalyticsReviewFunnelReleaseComparison},
		Query:                         &query,
		ReleaseComparison:             &api.FunnelReleaseComparisonEvidence{InsightFunnelReleaseComparison: evidence, EvaluatedAt: f.now},
	}
	req := insights.ReleaseFunnelDropOffRequest{Step: 1}
	paths, err := insights.CompareReleaseFunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, review, req, 30, f.now)
	extra := 2*perPeriod - api.AnalyticsMaxBreakdownValues
	event := api.InsightsOther
	if err != nil || len(paths.Before.Paths) != perPeriod || !slices.Contains(paths.After.Paths, insights.FunnelDropOffPath{Event: event, Accounts: int64(extra)}) {
		t.Fatalf("joint path buckets: %+v, %v", paths, err)
	}
	page, err := insights.ReleaseFunnelDropOffAccounts(f.ctx, f.store, f.scope.EnvironmentID, review,
		insights.ReleaseFunnelDropOffAccountsRequest{ReleaseFunnelDropOffRequest: req, Period: "after", Event: &event}, 30, f.now)
	if err != nil || page.Total != extra || len(page.Accounts) != extra {
		t.Fatalf("other path did not keep the joint bucket: %+v, %v", page, err)
	}
}
