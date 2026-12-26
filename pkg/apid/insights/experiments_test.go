package insights_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261205221000 §1: a funnel or retention experiment converts on app
// and server events only, and its CUPED baseline leaves out browser events.
func TestExperimentsIgnoreBrowserEvents(t *testing.T) {
	f := newFixture(t)
	a := f.customer(t, "a")
	h := time.Hour
	send := func(source, name string, ago time.Duration) {
		t.Helper()
		res, err := f.store.IngestFlagEvents(f.ctx, state.FlagEventIngest{Scope: f.scope, Quota: 1000, MaxNames: 10, Now: f.now, Source: source,
			Events: []state.FlagConversionEvent{f.ev(a, name, ago, nil)}, Analytics: true, MaxPropertyKeys: api.AnalyticsPropertyKeysMaxPerEnvironment})
		if err != nil || res.Accepted != 1 {
			t.Fatalf("ingest = %+v, %v", res, err)
		}
	}
	started := f.now.Add(-47 * h)
	funnel := state.FlagExperiment{EnvironmentID: f.scope.EnvironmentID, MetricKind: flags.ExperimentMetricFunnel, MetricEvent: "paid", StartedAt: &started,
		MetricDefinition: flags.MetricDefinition{Steps: []flags.MetricStep{{Event: "signup"}, {Event: "paid"}}, Window: "48h"}}
	retention := state.FlagExperiment{EnvironmentID: f.scope.EnvironmentID, MetricKind: flags.ExperimentMetricRetention, StartedAt: &started,
		MetricDefinition: flags.MetricDefinition{Return: &flags.MetricStep{Event: "paid"}, Period: "day", PeriodNumber: 1}}
	units := []state.FlagExperimentUnitRef{{CustomerID: a, FirstExposedAt: started}}
	conversions := func(x state.FlagExperiment) int {
		t.Helper()
		got, err := insights.ExperimentConversions(f.ctx, f.store, x, units)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}

	send(state.AnalyticsSourceBrowser, "signup", 9*h)
	send(state.AnalyticsSourceBrowser, "paid", 8*h)
	send(state.AnalyticsSourceBrowser, "signup", 50*h)
	for _, x := range []state.FlagExperiment{funnel, retention} {
		if n := conversions(x); n != 0 {
			t.Errorf("%s conversions on browser events = %d; want 0", x.MetricKind, n)
		}
	}
	pre, err := insights.PreValues(f.ctx, f.store, funnel, []string{a})
	if err != nil || pre[a] != 0 {
		t.Fatalf("pre-period value = %v, %v; want 0 from browser events", pre, err)
	}
	send(state.AnalyticsSourceServer, "signup", 7*h)
	send(state.AnalyticsSourceServer, "paid", 6*h)
	for _, x := range []state.FlagExperiment{funnel, retention} {
		if n := conversions(x); n != 1 {
			t.Errorf("%s conversions on server events = %d; want 1", x.MetricKind, n)
		}
	}
}
