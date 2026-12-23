package main

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routemonitor"
)

func TestRollbackTrafficPreview(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 40, 0, time.UTC)
	fixture := func() api.RouteMonitorReport {
		report := routemonitor.NewReport(api.RouteMonitorConfig{
			AppID: "e60cf860-c720-4b69-8915-6732a7ed3e95", Enabled: true, Revision: 3,
			Routes: []api.RouteMonitorRoute{
				{Method: "POST", Path: "/checkout", MaxP95MS: 500},
				{Method: "GET", Path: "/orders", Max5xxRateBPS: new(int64(0))},
			},
		}, now)
		report.DeploymentID = "8b8e9336-6a5c-4606-9376-291f2b856683"
		report.ObservationAnchor = new(report.Routes[0].Windows[0].Start.Add(-time.Minute))
		for i := range report.Routes[0].Windows {
			// Count only p95-eligible requests, even when total route traffic is higher.
			report.Routes[0].Windows[i].Observed = api.RouteHealthCounts{Requests: 1500, LatencyRequests: new(int64(400 + 100*i)), P95LatencyMS: new(800.0)}
			report.Routes[1].Windows[i].Observed.Requests = int64(201 + 9*i)
		}
		routemonitor.Evaluate(&report, "")
		return report
	}

	t.Run("lower eligible sample count across two minutes", func(t *testing.T) {
		report := fixture()
		p := buildRollbackTrafficPreview(report, true, 0, now)
		if p.Status != "likely_sparse" || len(p.Stages) != 2 || !p.GuardRegressions || p.MonitorRevision != report.Revision ||
			p.WindowStart == nil || !p.WindowStart.Equal(report.Routes[0].Windows[0].Start) {
			t.Fatalf("unexpected preview %+v", p)
		}
		first, second := p.Stages[0], p.Stages[1]
		if first.TrafficPercent != 10 || first.Status != "likely_sparse" || len(first.Signals) != 2 ||
			second.TrafficPercent != 50 || second.Status != "likely_sufficient" {
			t.Fatalf("unexpected stages %+v", p.Stages)
		}
		latency, errors := first.Signals[0], first.Signals[1]
		if latency.Metric != "p95" || latency.Path != "/checkout" || latency.MinimumObservedPerMinute != 400 ||
			latency.EstimatedTargetPerMinute != 40 || latency.EstimatedPredecessorPerMinute != 360 ||
			latency.RequiredPerDeploymentMinute != 100 || latency.Status != "likely_sparse" {
			t.Errorf("unexpected latency estimate %+v", latency)
		}
		if errors.Metric != "5xx" || errors.EstimatedTargetPerMinute != 20 ||
			errors.EstimatedPredecessorPerMinute != 180 || errors.Status != "likely_sufficient" {
			t.Errorf("unexpected error estimate %+v", errors)
		}
		if !strings.Contains(strings.Join(p.lines(), "\n"), "POST /checkout · p95 · ~40 target and ~360 predecessor samples/min, need 100 each") {
			t.Errorf("missing sparse route and signal in %v", p.lines())
		}
		plain := buildRollbackTrafficPreview(report, false, 0, now)
		if plain.GuardRegressions || !strings.Contains(strings.Join(plain.lines(), "\n"), "~40 target samples/min, need 100") {
			t.Errorf("unexpected unguarded output %v", plain.lines())
		}
	})

	t.Run("ignore pooled counts", func(t *testing.T) {
		report := fixture()
		report.ObservationAnchor = new(now.Add(-time.Hour))
		route := &report.Routes[1]
		for i := range route.Windows {
			route.Windows[i].Observed.Requests = 19
		}
		var ok bool
		route.PooledWindows, ok = routemonitor.PooledWindows(report.ObservationAnchor, now)
		if !ok {
			t.Fatal("expected pooled windows for the report")
		}
		for i := range route.PooledWindows {
			route.PooledWindows[i].Observed.Requests = 4000
		}
		routemonitor.Evaluate(&report, "")
		if route.EvidenceWindow != "pooled" {
			t.Fatal("expected an ample pooled observation")
		}
		p := buildRollbackTrafficPreview(report, true, 0, now)
		if len(p.Stages) != 2 || len(p.Stages[1].Signals) != 2 {
			t.Fatalf("missing traffic estimate %+v", p)
		}
		errors := p.Stages[1].Signals[1]
		if errors.MinimumObservedPerMinute != 19 || errors.EstimatedTargetPerMinute != 9 || errors.Status != "likely_sparse" {
			t.Fatalf("pooled evidence affected minute estimates: %+v", errors)
		}
	})

	t.Run("settled zero samples", func(t *testing.T) {
		report := fixture()
		for i := range report.Routes[0].Windows {
			report.Routes[0].Windows[i].Observed = api.RouteHealthCounts{}
		}
		routemonitor.Evaluate(&report, "")
		p := buildRollbackTrafficPreview(report, true, 0, now)
		if p.Status != "likely_sparse" || p.Stages[0].Signals[0].EstimatedTargetPerMinute != 0 {
			t.Fatalf("settled empty buckets should forecast sparse traffic: %+v", p)
		}
	})

	for _, tc := range []struct {
		name, reason string
		change       func(r *api.RouteMonitorReport)
	}{
		{"disabled", "monitor_disabled", func(r *api.RouteMonitorReport) { r.Enabled = false }},
		{"missing budget", "missing_route_budgets", func(r *api.RouteMonitorReport) { r.Routes = r.Routes[:1] }},
		{"unsettled", "awaiting_settled_windows", func(r *api.RouteMonitorReport) { r.ObservationAnchor = new(r.Routes[0].Windows[1].Start) }},
		{"malformed population", "invalid_monitor_report", func(r *api.RouteMonitorReport) { r.Routes[0].Windows[0].Observed.LatencyRequests = new(int64(2000)) }},
		{"unknown collection", "telemetry_unavailable", func(r *api.RouteMonitorReport) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := fixture()
			tc.change(&report)
			unavailable := ""
			if tc.name == "unknown collection" {
				unavailable = tc.reason
			}
			routemonitor.Evaluate(&report, unavailable)
			p := buildRollbackTrafficPreview(report, true, 0, now)
			if p.Status != "unavailable" || p.Reason != tc.reason || len(p.Stages) != 0 || p.DeploymentID != "" {
				t.Fatalf("unexpected estimate %+v", p)
			}
		})
	}

	p := buildRollbackTrafficPreview(fixture(), true, 0, now.Add(3*time.Minute))
	if p.Status != "unavailable" || p.Reason != "monitor_report_outside_freshness_window" {
		t.Fatalf("accepted an old report %+v", p)
	}
	if got := rollbackShare(math.MaxInt64, 50); got != math.MaxInt64/2 {
		t.Fatalf("large sample count overflowed: %d", got)
	}
	t.Run("project three-minute counts from settled minutes", func(t *testing.T) {
		p := buildRollbackTrafficPreview(fixture(), true, api.RollbackExtendedTrafficWindowSeconds, now)
		if p.Status != "likely_sufficient" || len(p.Stages) != 2 || p.WindowSeconds != 180 {
			t.Fatalf("unexpected fallback estimate %+v", p)
		}
		signal := p.Stages[0].Signals[0]
		if signal.EstimatedTargetPerMinute != 40 || signal.EstimatedTargetPerWindow == nil || *signal.EstimatedTargetPerWindow != 120 ||
			signal.EstimatedPredecessorPerWindow == nil || *signal.EstimatedPredecessorPerWindow != 1080 ||
			signal.RequiredPerDeploymentWindow != 100 ||
			!strings.Contains(strings.Join(p.lines(), "\n"), "p95 · ~120 target and ~1080 predecessor samples/window, need 100 each") {
			t.Fatalf("unexpected fallback estimates %+v\n%v", signal, p.lines())
		}
	})
}
