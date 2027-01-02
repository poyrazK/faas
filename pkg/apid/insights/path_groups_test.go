package insights_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261117084505 — property:KEY/N groups paths in series and funnels,
// and a unit counts once per group.
func TestBreakdownByPathGroup(t *testing.T) {
	f := newFixture(t)
	a, b := f.customer(t, "a"), f.customer(t, "b")
	view := func(customer, path string, ago time.Duration) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: customer, Name: "page_viewed", At: f.now.Add(-ago), Properties: map[string]string{"path": path}}
	}
	f.track(t,
		view(a, "/articles/one", 5*time.Hour), view(a, "/articles/two", 4*time.Hour), view(b, "/pricing", 3*time.Hour),
		f.ev(a, "signup", time.Hour, nil),
	)
	series, err := insights.Series(f.ctx, f.store, insights.SeriesQuery{EnvironmentID: f.scope.EnvironmentID, Event: "page_viewed",
		By: "property:path/1", Interval: "week", Range: f.week()})
	if err != nil || series.By != "property:path/1" || len(series.Points) != 2 ||
		series.Points[0].Breakdown != "/articles/*" || series.Points[0].Events != 2 || series.Points[0].Units != 1 ||
		series.Points[1].Breakdown != "/pricing" {
		t.Fatalf("series = %+v, %v", series, err)
	}
	funnel, err := insights.Funnel(f.ctx, f.store, insights.FunnelQuery{EnvironmentID: f.scope.EnvironmentID, Range: f.week(),
		Request: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "page_viewed"}, {Event: "signup"}}, By: "property:path/1"}})
	if err != nil || len(funnel.Breakdowns) != 2 {
		t.Fatalf("funnel = %+v, %v", funnel, err)
	}
	for _, by := range funnel.Breakdowns {
		signups := map[string]int64{"/articles/*": 1, "/pricing": 0}
		if want, ok := signups[by.Value]; !ok || by.Steps[1].Units != want {
			t.Errorf("funnel %q = %+v", by.Value, by.Steps)
		}
	}
}

func TestParseBreakdownPathGroup(t *testing.T) {
	for spec, valid := range map[string]bool{
		"property:path": true, "property:path/1": true, "property:path/5": true, "profile:team/2": true,
		"property:path/0": false, "property:path/6": false, "property:path/": false, "property:path/x": false,
		"property:/1": false, "flag:checkout/1": false, "path/1": false,
	} {
		if _, err := insights.ParseBreakdown(spec); (err == nil) != valid || err != nil && !errors.Is(err, insights.ErrInvalid) {
			t.Errorf("ParseBreakdown(%q) = %v; want valid %v", spec, err, valid)
		}
	}
}
