package insights_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFunnelPeriodEntrySegmentsAndAccounts(t *testing.T) {
	f := newFixture(t)
	currentAt, previousAt := 25*time.Hour, 49*time.Hour
	a, b, c, d := f.customer(t, "a"), f.customer(t, "b"), f.customer(t, "c"), f.customer(t, "d")
	start := func(id, device string, ago time.Duration) state.FlagConversionEvent {
		e := f.ev(id, "signup", ago, nil)
		e.Properties = map[string]string{"device": device, "source": "web"}
		return e
	}
	finish := func(id string, ago time.Duration) state.FlagConversionEvent {
		return f.ev(id, "activated", ago, nil)
	}
	f.track(t,
		start(a, "mobile", previousAt), start(b, "mobile", previousAt),
		start(c, "desktop", previousAt), start(d, "desktop", previousAt),
		finish(a, previousAt-2*time.Hour), finish(b, previousAt-2*time.Hour), finish(c, previousAt-2*time.Hour),
		start(a, "mobile", currentAt), start(b, "desktop", currentAt),
		start(c, "desktop", currentAt), start(d, "desktop", currentAt),
		start(a, "desktop", currentAt-time.Minute), // The first matching entry supplies the segment.
		finish(c, currentAt-2*time.Hour),
	)
	req := api.InsightFunnelPeriodRequest{RangeDays: 1, SegmentProperty: "device", Funnel: api.InsightFunnelRequest{
		Window: "24h", Steps: []api.InsightStepRequest{{Event: "signup", Where: map[string]string{"source": "web"}}, {Event: "activated"}},
	}}
	got, err := insights.CompareFunnelPeriods(f.ctx, f.store, f.scope.EnvironmentID, req, 30, f.now)
	if err != nil || got.Segments == nil || len(got.Segments.Rows) != 2 || got.Segments.Impact == nil {
		t.Fatalf("segments = %+v, err = %v", got.Segments, err)
	}
	mobile, desktop := got.Segments.Rows[0], got.Segments.Rows[1]
	if mobile.Filter.Value == nil || *mobile.Filter.Value != "mobile" || mobile.Current.Entrants != 1 || mobile.Current.Converted != 0 ||
		mobile.Previous.Entrants != 2 || mobile.Previous.Converted != 2 || desktop.Current.Entrants != 3 || desktop.Current.Converted != 1 {
		t.Fatalf("expected mobile to lead the decline with matching counts: %+v", got.Segments.Rows)
	}
	for name, pair := range map[string][2]float64{
		"overall change":       {got.Segments.Impact.Contribution, -0.5},
		"mobile contribution":  {mobile.Impact.Contribution, -0.5},
		"mobile rate effect":   {mobile.Impact.ConversionRate, -0.375},
		"mobile mix effect":    {mobile.Impact.EntrantMix, -0.125},
		"desktop contribution": {desktop.Impact.Contribution, 0},
		"combined effects":     {got.Segments.Impact.ConversionRate + got.Segments.Impact.EntrantMix, -0.5},
	} {
		if math.Abs(pair[0]-pair[1]) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, pair[0], pair[1])
		}
	}
	for _, side := range []struct {
		period api.InsightFunnel
		step   int
		count  int
	}{
		{got.Current, 1, 1}, {got.Previous, 2, 2},
	} {
		funnel := req.Funnel
		funnel.From, funnel.Until = &side.period.From, &side.period.Until
		accounts, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, insights.FunnelAccountsRequest{
			Funnel: funnel, Step: side.step, Outcome: "reached", FullConversionWindow: true, Segment: &mobile.Filter,
		}, insights.Range{From: side.period.From, Until: side.period.Until}, f.now)
		if err != nil || accounts.Total != side.count || len(accounts.Accounts) != side.count {
			t.Fatalf("segment drill-down = %+v, %v", accounts, err)
		}
		for _, account := range accounts.Accounts {
			if account.CustomerID != a && (side.step != 2 || account.CustomerID != b) {
				t.Errorf("unexpected account in mobile segment: %+v", account)
			}
		}
	}
}

func TestFunnelPeriodsLetEntrantsCompleteAndMatchAccountDrilldown(t *testing.T) {
	f := newFixture(t)
	const day = 24 * time.Hour
	const hour = time.Hour
	until, middle, oldest := f.now.Add(-day), f.now.Add(-2*day), f.now.Add(-3*day)
	prior, late := f.customer(t, "prior"), f.customer(t, "late")
	boundary, followUp := f.customer(t, "boundary"), f.customer(t, "follow-up")
	tooRecent, outsider := f.customer(t, "recent"), f.customer(t, "outsider")
	event := func(id, name string, at time.Time, properties map[string]string) state.FlagConversionEvent {
		item := f.ev(id, name, f.now.Sub(at), nil)
		item.Properties = properties
		return item
	}
	filter := map[string]string{"format": "csv"}
	f.track(t,
		event(prior, "export_started", middle.Add(-hour), nil),
		event(prior, "export_completed", middle.Add(hour), map[string]string{"format": "json"}),
		event(prior, "export_completed", middle.Add(2*hour), filter),
		event(late, "export_started", oldest, nil),
		event(late, "export_completed", middle.Add(time.Microsecond), filter),
		event(boundary, "export_started", middle, nil),
		event(boundary, "export_completed", middle.Add(hour), filter),
		event(followUp, "export_started", until.Add(-hour), nil),
		event(followUp, "export_completed", until.Add(2*hour), filter),
		event(tooRecent, "export_started", until, nil),
		event(tooRecent, "export_completed", until.Add(hour), filter),
		event(outsider, "export_started", middle, nil),
		event(outsider, "export_completed", middle.Add(hour), filter),
	)
	cohort, err := f.store.CreateAnalyticsCohort(f.ctx, state.AnalyticsCohort{
		AccountID: f.scope.AccountID, EnvironmentID: f.scope.EnvironmentID, Key: "exporters",
	}, api.AnalyticsCohortsMaxPerEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.ReplaceAnalyticsCohortMembers(f.ctx, cohort, []string{prior, late, boundary, followUp, tooRecent}, false, cohort.RefreshRequestedAt.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	req := api.InsightFunnelPeriodRequest{RangeDays: 1, Funnel: api.InsightFunnelRequest{
		Steps:  []api.InsightStepRequest{{Event: "export_started"}, {Event: "export_completed", Where: filter}},
		Window: "24h", Cohort: cohort.Key,
	}}
	got, err := insights.CompareFunnelPeriods(f.ctx, f.store, f.scope.EnvironmentID, req, 30, f.now)
	if err != nil || !got.Current.From.Equal(middle) || !got.Current.Until.Equal(until) ||
		!got.Previous.From.Equal(oldest) || !got.Previous.Until.Equal(middle) || got.RangeDays != 1 {
		t.Fatalf("entry windows = %+v, %v", got, err)
	}
	if got.Current.Cohort == nil || got.Previous.Cohort == nil || !got.Current.Cohort.RefreshedAt.Equal(got.Previous.Cohort.RefreshedAt) {
		t.Fatalf("period comparison did not use one cohort version: %+v", got)
	}
	for _, side := range []struct {
		funnel  api.InsightFunnel
		samples int64
		median  float64
		first   string
	}{
		{got.Current, 2, 7_200_000, followUp},
		{got.Previous, 1, 10_800_000, prior},
	} {
		steps := side.funnel.Steps
		if steps[0].Units != 2 || steps[1].Units != side.samples || steps[1].Timing == nil ||
			steps[1].Timing.Samples != side.samples || steps[1].Timing.P50MS != side.median || steps[1].Timing.P90MS != 10_800_000 {
			t.Fatalf("matched conversions and timing = %+v", steps)
		}
		drill := insights.FunnelAccountsRequest{Funnel: req.Funnel, Step: 2, Outcome: "reached", Sort: "slowest",
			CohortRefreshedAt: &side.funnel.Cohort.RefreshedAt, FullConversionWindow: true}
		drill.Funnel.From, drill.Funnel.Until = &side.funnel.From, &side.funnel.Until
		rng := insights.Range{From: side.funnel.From, Until: side.funnel.Until}
		page, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, drill, rng, f.now)
		if err != nil || page.Total != int(side.samples) || len(page.Accounts) != int(side.samples) ||
			page.Accounts[0].CustomerID != side.first || !page.Accounts[0].Events[1].At.After(side.funnel.Until) || !page.AsOf.Equal(side.funnel.Until.Add(day)) {
			t.Fatalf("period accounts = %+v, %v", page, err)
		}
		rng.From = rng.From.Add(hour)
		if _, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, drill, rng, f.now); !errors.Is(err, insights.ErrInvalid) {
			t.Fatalf("clipped drill-down = %v", err)
		}
	}
	legacy, err := insights.Funnel(f.ctx, f.store, insights.FunnelQuery{EnvironmentID: f.scope.EnvironmentID,
		Request: req.Funnel, Range: insights.Range{From: middle, Until: until}})
	if err != nil || legacy.Steps[1].Units != 1 {
		t.Fatalf("ordinary cohort funnel = %+v, %v", legacy, err)
	}
}

func TestFunnelPeriodsShortenBothEntryWindowsEqually(t *testing.T) {
	f := newFixture(t)
	req := api.InsightFunnelPeriodRequest{RangeDays: 7, Funnel: api.InsightFunnelRequest{
		Steps: []api.InsightStepRequest{{Event: "start"}, {Event: "finish"}}, Window: "24h",
	}}
	got, err := insights.CompareFunnelPeriods(f.ctx, f.store, f.scope.EnvironmentID, req, 7, f.now)
	if err != nil || got.RangeDays != 3 || got.RequestedRangeDays != 7 ||
		got.Current.Until.Sub(got.Current.From) != 72*time.Hour || got.Previous.Until.Sub(got.Previous.From) != 72*time.Hour ||
		!got.Previous.Until.Equal(got.Current.From) || !got.Current.Until.Add(24*time.Hour).Equal(f.now) {
		t.Fatalf("shortened entry windows = %+v, %v", got, err)
	}
	if _, err := insights.CompareFunnelPeriods(f.ctx, f.store, f.scope.EnvironmentID, req, 2, f.now); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("insufficient retained history = %v", err)
	}
}
