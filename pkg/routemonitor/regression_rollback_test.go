package routemonitor

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRegressionRollbackWaitsForEnoughTrafficAndKeepsConfirmedWindow(t *testing.T) {
	from := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	rollback := api.RouteRegressionRollback{From: from, Status: "waiting"}
	baseline := api.RouteMonitorRegressionWindow{Requests: 100}
	firstEnd := from.Add(RegressionWindow)
	first := api.RouteMonitorRegressionWindow{From: from, Until: firstEnd, Requests: 42}
	if _, ready, _ := RegressionRollbackWindow(&rollback, from); ready {
		t.Fatal("rollback must wait for a full settled window")
	}
	if reason := ApplyRegressionRollbackWindow(&rollback, baseline, first, firstEnd, false); reason != "insufficient_requests" ||
		rollback.Status != "waiting" || rollback.Comparison.Impact != nil {
		t.Fatalf("quiet first window should wait: %+v", rollback)
	}
	rollback.Checks = append(rollback.Checks, api.RouteRegressionRollbackCheck{Until: &firstEnd})
	if _, ready, _ := RegressionRollbackWindow(&rollback, firstEnd); ready {
		t.Fatal("an already saved window must not run again")
	}
	secondEnd := firstEnd.Add(RegressionWindow)
	second := api.RouteMonitorRegressionWindow{From: from, Until: secondEnd, Requests: 118}
	if _, ready, final := RegressionRollbackWindow(&rollback, secondEnd); !ready || final {
		t.Fatalf("second settled window should be ready: ready=%v final=%v", ready, final)
	}
	if reason := ApplyRegressionRollbackWindow(&rollback, baseline, second, secondEnd, false); reason != "" ||
		rollback.Status != "recovered" || rollback.Comparison.Window.Requests != 118 {
		t.Fatalf("two settled windows should verify recovery: %+v", rollback)
	}
	confirmed := rollback.Comparison
	noisy := api.RouteMonitorRegressionWindow{Requests: 300, BreachMin: 40, BreachMax: 40}
	ApplyRegressionRollbackWindow(&rollback, baseline, noisy, secondEnd.Add(RegressionWindow), false)
	if rollback.Status != "recovered" || rollback.Comparison != confirmed || !rollback.Until.Equal(secondEnd) {
		t.Fatal("customer follow-up changed the confirmed route comparison")
	}
}

func TestRegressionRollbackStopsAtHorizonOrCoverageGap(t *testing.T) {
	from := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	rollback := api.RouteRegressionRollback{From: from, Status: "waiting", FollowUpPending: true}
	horizon := from.Add(4 * RegressionWindow)
	if until, ready, final := RegressionRollbackWindow(&rollback, from.Add(2*time.Hour)); !ready || !final || !until.Equal(horizon) {
		t.Fatalf("delayed verification exceeded its window budget: %s (%v/%v)", until, ready, final)
	}
	quiet := api.RouteMonitorRegressionWindow{From: from, Until: horizon, Requests: 42}
	ApplyRegressionRollbackWindow(&rollback, api.RouteMonitorRegressionWindow{Requests: 100}, quiet, horizon, true)
	if rollback.Status != "inconclusive" || rollback.Reason != "insufficient_requests" {
		t.Fatalf("quiet horizon should be inconclusive: %+v", rollback)
	}

	var gap = api.RouteRegressionRollback{From: from, Status: "waiting", FollowUpPending: true}
	StopRegressionRollback(&gap, horizon, "incomplete_telemetry")
	if gap.Status != "inconclusive" || gap.Reason != "incomplete_telemetry" || gap.FollowUpPending || gap.Comparison != nil {
		t.Fatalf("gap must stop verification without inventing sample evidence: %+v", gap)
	}
}
