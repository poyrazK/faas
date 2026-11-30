package routemonitor

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRegressionWindowEndWaitsForSettlement(t *testing.T) {
	boundary := time.Date(2026, 11, 27, 14, 30, 0, 0, time.UTC)
	if got := RegressionWindowEnd(boundary.Add(api.RequestAnalyticsSettleLag - time.Nanosecond)); !got.Equal(boundary.Add(-RegressionWindow)) {
		t.Fatalf("unsettled window ended at %s", got)
	}
	if got := RegressionWindowEnd(boundary.Add(api.RequestAnalyticsSettleLag)); !got.Equal(boundary) {
		t.Fatalf("settled window ended at %s", got)
	}
}

func TestRegressionShadowRanksAndKeepsTheOpeningBaseline(t *testing.T) {
	until := time.Date(2026, 11, 27, 14, 30, 0, 0, time.UTC)
	report := api.RouteMonitorReport{DeploymentID: "serving", Revision: 4, CheckedAt: until.Add(api.RequestAnalyticsSettleLag)}
	sample := func(path string, end time.Time, currentRequests, currentMin, currentMax, previousBreaches int64) RegressionObservation {
		return RegressionObservation{
			Route: api.RouteMonitorRoute{Method: "POST", Path: path, MaxP95MS: 555},
			Baseline: api.RouteMonitorRegressionWindow{
				From: end.Add(-2 * RegressionWindow), Until: end.Add(-RegressionWindow),
				Requests: 100, BreachMin: previousBreaches, BreachMax: previousBreaches + 1,
			},
			Current: api.RouteMonitorRegressionWindow{
				From: end.Add(-RegressionWindow), Until: end,
				Requests: currentRequests, BreachMin: currentMin, BreachMax: currentMax,
			},
		}
	}
	var prior api.RouteMonitorRegressionShadow
	opened := EvaluateRegressionShadow(prior, report, until, "available", []RegressionObservation{
		sample("/cart", until, 200, 36, 38, 5),
		sample("/checkout", until, 200, 60, 65, 5),
		sample("/sparse", until, 99, 99, 99, 5),
		sample("/volume", until, 200, 10, 10, 5),
		sample("/ambiguous", until, 200, 20, 28, 5),
	})
	if len(opened.Incidents) != 2 || opened.ScoredRoutes != 4 {
		t.Fatalf("wrong opening or sample handling: %+v", opened)
	}
	checkout := opened.Incidents[0]
	if checkout.Path != "/checkout" || checkout.ExpectedMin != 10 || checkout.ExpectedMax != 12 ||
		checkout.ExcessMin != 48 || checkout.ExcessMax != 55 || checkout.ID == "" {
		t.Fatalf("wrong rank or traffic-normalized impact: %+v", checkout)
	}

	until = until.Add(RegressionWindow)
	report.CheckedAt = until.Add(api.RequestAnalyticsSettleLag)
	growing := EvaluateRegressionShadow(opened, report, until, "available", []RegressionObservation{
		// An adjacent baseline that includes the slowdown would mask it.
		sample("/checkout", until, 200, 100, 105, 50),
	})
	if got := growing.Incidents[0]; got.ID != checkout.ID || got.Status != "open" ||
		got.ExpectedMax != checkout.ExpectedMax || got.ExcessMin != 88 {
		t.Fatalf("ongoing incident did not preserve the baseline: %+v", got)
	}
	if duplicate := EvaluateRegressionShadow(growing, report, until, "available", nil); duplicate.Incidents[0] != growing.Incidents[0] {
		t.Fatal("replaying a settled window changed the incident")
	}

	until = until.Add(RegressionWindow)
	gapped := EvaluateRegressionShadow(growing, report, until, "incomplete_telemetry", nil)
	if gapped.ScoredRoutes != 0 || gapped.Incidents[0] != growing.Incidents[0] {
		t.Fatalf("incomplete evidence changed the active incident: %+v", gapped)
	}
	until = until.Add(RegressionWindow)
	sparse := EvaluateRegressionShadow(gapped, report, until, "available", []RegressionObservation{
		sample("/checkout", until, 80, 0, 0, 50),
	})
	if sparse.ScoredRoutes != 0 || sparse.Incidents[0] != growing.Incidents[0] {
		t.Fatalf("sparse recovery changed the active incident: %+v", sparse)
	}
	until = until.Add(RegressionWindow)
	recovered := EvaluateRegressionShadow(sparse, report, until, "available", []RegressionObservation{
		sample("/checkout", until, 200, 9, 12, 50),
	})
	if got := recovered.Incidents[1]; got.ID != checkout.ID || got.Status != "recovered" {
		t.Fatalf("recovery changed the identity or stayed open: %+v", got)
	}

	report.Revision++
	reset := EvaluateRegressionShadow(recovered, report, until, "available", nil)
	if len(reset.Incidents) != 0 || reset.Revision != report.Revision {
		t.Fatalf("old incident survived a budget revision: %+v", reset)
	}
}

func TestCompareRegressionRollbackWindows(t *testing.T) {
	baseline := api.RouteMonitorRegressionWindow{Requests: 200, BreachMin: 8, BreachMax: 12}
	cases := []struct {
		name                           string
		requests, breachMin, breachMax int64
		status                         string
		min, max                       float64
	}{
		{"recovered at higher volume", 400, 16, 20, "recovered", -8, 4},
		{"still regressed", 400, 35, 38, "still_regressed", 11, 22},
		{"bucket range crosses threshold", 400, 30, 35, "uncertain_breach_count", 6, 19},
		{"insufficient requests", 99, 0, 0, "insufficient_requests", 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, status := CompareRegressionWindows(baseline, api.RouteMonitorRegressionWindow{
				Requests: c.requests, BreachMin: c.breachMin, BreachMax: c.breachMax,
			})
			if status != c.status || got.ExcessMin != c.min || got.ExcessMax != c.max {
				t.Fatalf("status=%s impact=%+v, expected %s (%v, %v)", status, got, c.status, c.min, c.max)
			}
		})
	}
}
