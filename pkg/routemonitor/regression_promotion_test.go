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

// A gap or a missed check in the first window after a release must not drop
// the previous release's reference: the next scored window still compares
// with it, not with the new release's own previous window.
func TestRegressionStateKeepsPromotionReferenceAcrossFirstWindowGap(t *testing.T) {
	anchor := time.Date(2026, 11, 27, 14, 30, 0, 0, time.UTC)
	route := api.RouteMonitorRoute{Method: "POST", Path: "/checkout", MaxP95MS: 550}
	for _, tc := range []struct {
		name  string
		first func(RegressionState, api.RouteMonitorReport) RegressionState
	}{
		{"telemetry gap", func(prior RegressionState, report api.RouteMonitorReport) RegressionState {
			until := anchor.Add(RegressionWindow)
			report.CheckedAt = until.Add(api.RequestAnalyticsSettleLag)
			return UpdateRegressionState(prior, report, until, "incomplete_telemetry", nil)
		}},
		{"missed check", func(prior RegressionState, _ api.RouteMonitorReport) RegressionState { return prior }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prior := RegressionState{
				RouteMonitorRegressionShadow: api.RouteMonitorRegressionShadow{DeploymentID: "stable", Revision: 2, WindowUntil: anchor},
				HealthyWindows: []RegressionHealthyWindow{{RouteIndex: 0, BudgetMS: 550, Window: api.RouteMonitorRegressionWindow{
					From: anchor.Add(-RegressionWindow), Until: anchor, Requests: 200, BreachMin: 8, BreachMax: 8,
				}}},
			}
			report := api.RouteMonitorReport{
				DeploymentID: "new", Revision: 2, ObservationAnchor: &anchor,
				Routes: []api.RouteMonitorFinding{{Route: route}},
			}
			afterFirst := tc.first(prior, report)
			until := anchor.Add(2 * RegressionWindow)
			report.CheckedAt = until.Add(api.RequestAnalyticsSettleLag)
			got := UpdateRegressionState(afterFirst, report, until, "available", []RegressionObservation{{Route: route,
				Current: api.RouteMonitorRegressionWindow{From: until.Add(-RegressionWindow), Until: until, Requests: 300, BreachMin: 80, BreachMax: 80},
				// What the store would pass: the new release's own previous window.
				Baseline: api.RouteMonitorRegressionWindow{From: anchor, Until: anchor.Add(RegressionWindow), Requests: 300, BreachMin: 80, BreachMax: 80},
			}})
			if len(got.Incidents) != 1 || got.Incidents[0].BaselineDeploymentID != "stable" || got.Incidents[0].Baseline.Requests != 200 {
				t.Fatalf("wanted a regression against the previous release: %+v", got)
			}
			if got.Promotion != nil {
				t.Fatalf("a scored route should use up its reference: %+v", got.Promotion)
			}
		})
	}
}

// A second release within the hour, before the first was scored, inherits the
// references the first was still waiting to use, attributed to their release.
func TestRegressionStateCarriesPromotionAcrossSecondRelease(t *testing.T) {
	anchorB := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	anchorC := anchorB.Add(20 * time.Minute)
	route := api.RouteMonitorRoute{Method: "POST", Path: "/checkout", MaxP95MS: 550}
	prior := RegressionState{
		RouteMonitorRegressionShadow: api.RouteMonitorRegressionShadow{DeploymentID: "a", Revision: 2, WindowUntil: anchorB},
		HealthyWindows: []RegressionHealthyWindow{{RouteIndex: 0, BudgetMS: 550, Window: api.RouteMonitorRegressionWindow{
			From: anchorB.Add(-RegressionWindow), Until: anchorB, Requests: 200, BreachMin: 8, BreachMax: 8,
		}}},
	}
	report := api.RouteMonitorReport{
		DeploymentID: "b", Revision: 2, ObservationAnchor: &anchorB,
		Routes: []api.RouteMonitorFinding{{Route: route}},
	}
	until := anchorB.Add(RegressionWindow)
	report.CheckedAt = until.Add(api.RequestAnalyticsSettleLag)
	gap := UpdateRegressionState(prior, report, until, "incomplete_telemetry", nil)
	if gap.Promotion == nil {
		t.Fatalf("release B's gap dropped release A's reference: %+v", gap)
	}

	report.DeploymentID, report.ObservationAnchor = "c", &anchorC
	until = FirstSettledRegressionWindow(anchorC)
	report.CheckedAt = until.Add(api.RequestAnalyticsSettleLag)
	got := UpdateRegressionState(gap, report, until, "available", []RegressionObservation{{Route: route,
		Current: api.RouteMonitorRegressionWindow{From: until.Add(-RegressionWindow), Until: until, Requests: 300, BreachMin: 80, BreachMax: 80},
	}})
	if len(got.Incidents) != 1 || got.Incidents[0].BaselineDeploymentID != "a" || got.Incidents[0].Baseline.Requests != 200 {
		t.Fatalf("wanted release C compared with release A: %+v", got)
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
		{"reference expired", anchor, 2, 550, 200, anchor.Add(75 * time.Minute), "available"},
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
