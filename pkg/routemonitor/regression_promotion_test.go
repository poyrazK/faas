package routemonitor

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRegressionStateComparesFirstSettledWindowAfterPromotion(t *testing.T) {
	at := time.Date(2026, 11, 27, 14, 30, 0, 0, time.UTC)
	route := api.RouteMonitorRoute{Method: "POST", Path: "/checkout", MaxP95MS: 550}
	report := api.RouteMonitorReport{
		DeploymentID: "stable", Revision: 2, CheckedAt: at.Add(api.RequestAnalyticsSettleLag),
		Routes: []api.RouteMonitorFinding{{Route: route}},
	}
	sample := func(until time.Time, requests, breaches int64) RegressionObservation {
		return RegressionObservation{Route: route, Current: api.RouteMonitorRegressionWindow{
			From: until.Add(-RegressionWindow), Until: until, Requests: requests, BreachMin: breaches, BreachMax: breaches,
		}}
	}
	stable := UpdateRegressionState(RegressionState{}, report, at, "available", []RegressionObservation{sample(at, 200, 8)})
	if len(stable.HealthyWindows) != 1 || len(stable.Incidents) != 0 {
		t.Fatalf("the first healthy sample should be retained: %+v", stable)
	}
	promotion := at.Add(6 * time.Minute)
	until := at.Add(2 * RegressionWindow)
	if got := FirstSettledRegressionWindow(promotion); !got.Equal(until) {
		t.Fatalf("partial promotion minute was included: %v", got)
	}
	report.DeploymentID, report.ObservationAnchor, report.CheckedAt = "new", &promotion, until.Add(api.RequestAnalyticsSettleLag)
	affected := sample(until, 300, 80)
	next := UpdateRegressionState(stable, report, until, "available", []RegressionObservation{affected})
	if len(next.Incidents) != 1 || len(next.HealthyWindows) != 0 {
		t.Fatalf("wanted a regression on the first complete new release window: %+v", next)
	}
	opened := next.Incidents[0]
	if opened.BaselineDeploymentID != "stable" || opened.Baseline.Requests != 200 ||
		opened.Current.Requests != 300 || opened.ExpectedMax != 12 || opened.ExcessMin != 68 {
		t.Fatalf("wrong promotion comparison: %+v", opened)
	}

	until = until.Add(RegressionWindow)
	report.CheckedAt = until.Add(api.RequestAnalyticsSettleLag)
	continued := UpdateRegressionState(next, report, until, "available", []RegressionObservation{sample(until, 300, 70)})
	if len(continued.Incidents) != 1 || continued.Incidents[0].ID != opened.ID ||
		continued.Incidents[0].BaselineDeploymentID != "stable" {
		t.Fatalf("continuation lost the opening release: %+v", continued)
	}
	until = until.Add(RegressionWindow)
	report.CheckedAt = until.Add(api.RequestAnalyticsSettleLag)
	recovered := UpdateRegressionState(continued, report, until, "available", []RegressionObservation{sample(until, 300, 9)})
	if len(recovered.Incidents) != 1 || recovered.Incidents[0].ID != opened.ID ||
		recovered.Incidents[0].Status != "recovered" || len(recovered.HealthyWindows) != 1 {
		t.Fatalf("recovery should retain identity and record the healthy new release: %+v", recovered)
	}
}

func TestRegressionStateRejectsIneligiblePromotionReferences(t *testing.T) {
	anchor := time.Date(2026, 11, 27, 14, 30, 0, 0, time.UTC)
	route := api.RouteMonitorRoute{Method: "GET", Path: "/status", MaxP95MS: 550}
	for _, tc := range []struct {
		name         string
		baselineEnd  time.Time
		revision     int64
		budget       int64
		currentCount int64
		windowEnd    time.Time
		status       string
	}{
		{"changed config", anchor, 3, 550, 200, anchor.Add(15 * time.Minute), "available"},
		{"changed budget", anchor, 2, 500, 200, anchor.Add(15 * time.Minute), "available"},
		{"stale reference", anchor.Add(-75 * time.Minute), 2, 550, 200, anchor.Add(15 * time.Minute), "available"},
		{"reference overlaps promotion", anchor.Add(15 * time.Minute), 2, 550, 200, anchor.Add(15 * time.Minute), "available"},
		{"missed first window", anchor, 2, 550, 200, anchor.Add(30 * time.Minute), "available"},
		{"sparse current", anchor, 2, 550, 50, anchor.Add(15 * time.Minute), "available"},
		{"telemetry gap", anchor, 2, 550, 200, anchor.Add(15 * time.Minute), "incomplete_telemetry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := RegressionState{
				RouteMonitorRegressionShadow: api.RouteMonitorRegressionShadow{DeploymentID: "prior", Revision: tc.revision},
				HealthyWindows: []RegressionHealthyWindow{{RouteIndex: 0, BudgetMS: tc.budget, Window: api.RouteMonitorRegressionWindow{
					From: tc.baselineEnd.Add(-RegressionWindow), Until: tc.baselineEnd, Requests: 200,
				}}},
			}
			next := api.RouteMonitorReport{
				DeploymentID: "new", Revision: 2, ObservationAnchor: &anchor, CheckedAt: tc.windowEnd.Add(api.RequestAnalyticsSettleLag),
				Routes: []api.RouteMonitorFinding{{Route: route}},
			}
			var observations []RegressionObservation
			if tc.status == "available" {
				observations = []RegressionObservation{{Route: route, Current: api.RouteMonitorRegressionWindow{
					From: tc.windowEnd.Add(-RegressionWindow), Until: tc.windowEnd, Requests: tc.currentCount, BreachMin: 30, BreachMax: 30,
				}}}
			}
			got := UpdateRegressionState(prior, next, tc.windowEnd, tc.status, observations)
			if len(got.Incidents) != 0 || got.ScoredRoutes != 0 {
				t.Fatalf("scored ineligible comparison: %+v", got)
			}
		})
	}
}
