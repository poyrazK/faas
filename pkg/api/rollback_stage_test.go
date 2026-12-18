package api_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCheckedRollbackProgressiveReceipt(t *testing.T) {
	const target = "9b6cbcd6-ead3-43a0-95fc-5538afad863a"
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	policy := api.DefaultDatabaseSwitchHealthPolicy()
	probes := func(at time.Time) []api.DatabaseSwitchProbe {
		return []api.DatabaseSwitchProbe{{Path: "/ready", ObservedDeploymentID: target, Status: api.PromotionServingVerified, HTTPStatus: 204, CheckedAt: at}}
	}
	evidence := func(start time.Time) api.RollbackLiveTraffic {
		end, checked, deadline := start.Add(2*time.Minute), start.Add(3*time.Minute), start.Add(5*time.Minute)
		return api.RollbackLiveTraffic{Status: "passed", MonitorRevision: 1, VerifyLatency: true, Method: "GET", Path: "/checkout", MaxP95MS: 500,
			P95LatencyMS: []float64{100, 200}, LatencyRequests: []int64{150, 200}, ObserveAfter: &start, CheckedAt: &checked, Deadline: &deadline,
			WindowStart: &start, WindowEnd: &end}
	}
	cutover := base.Add(9 * time.Minute)
	finish := cutover.Add(time.Minute)
	full := evidence(cutover)
	full.RouteGeneration = 77
	r := api.RollbackOperation{Progressive: true, ID: "op", TargetDeploymentID: target, Status: "complete", AuditID: "audit",
		CreatedAt: base, CompletedAt: &cutover, VerificationPaths: []string{"/ready"}, LiveTraffic: &full,
		PreCutoverHealth: &api.RollbackPreCutoverHealth{Status: "passed", StartedAt: &base, CheckedAt: &base, Probes: probes(base)},
		Verification: &api.DatabaseSwitchVerification{Policy: policy, Current: &api.DatabaseSwitchVerificationRun{ID: "op", Status: "passed",
			StartedAt: cutover, StableSince: &cutover, Rounds: 3, Successes: 3, FinishedAt: &finish, Probes: probes(finish)}}}
	for i, percent := range []int{10, 50} {
		if r.VerifiedProduction() {
			t.Fatal("accepted incomplete stage history")
		}
		start := base.Add(time.Duration(1+4*i) * time.Minute)
		g := evidence(start)
		r.Stages = append(r.Stages, api.RollbackStage{TrafficPercent: percent, StartedAt: start, HealthySince: &start, LastHealthyAt: g.CheckedAt, Successes: 5, Traffic: g})
	}
	if !r.VerifiedProduction() {
		t.Fatal("complete staged rollback rejected")
	}
	for _, change := range []func(*api.RollbackStage){
		func(s *api.RollbackStage) { s.TrafficPercent = 10 },
		func(s *api.RollbackStage) { s.Traffic.MonitorRevision++ },
		func(s *api.RollbackStage) { s.Successes = 1 },
		func(s *api.RollbackStage) { s.Traffic.LatencyRequests = []int64{99, 120} },
		func(s *api.RollbackStage) { s.RestoredAt = &finish },
		func(s *api.RollbackStage) { s.Traffic = r.Stages[0].Traffic },
	} {
		stage := r.Stages[1]
		change(&r.Stages[1])
		if r.VerifiedProduction() {
			t.Fatalf("accepted invalid stage %+v", r.Stages[1])
		}
		r.Stages[1] = stage
	}
	withoutGuard := api.RollbackRequestHash("app", r.CheckedRequest())
	r.GuardRegressions = true
	if withoutGuard == api.RollbackRequestHash("app", r.CheckedRequest()) || r.VerifiedProduction() {
		t.Fatal("guarded request was indistinguishable or accepted without both guard decisions")
	}
	withoutLatencyUndo := api.RollbackRequestHash("app", r.CheckedRequest())
	r.UndoOnLatencyFailure = true
	if !r.CheckedRequest().UndoOnLatencyFailure || withoutLatencyUndo == api.RollbackRequestHash("app", r.CheckedRequest()) {
		t.Fatal("latency undo consent was absent from the checked request binding")
	}
	for i := range r.Stages {
		stage := &r.Stages[i]
		stage.Routing = &api.RollbackRouting{Generation: int64(i + 1), Status: "applied", ExpectedGateways: 1, AcknowledgedGateways: 1, AppliedAt: &stage.StartedAt}
		stage.Traffic.RouteGeneration = stage.Routing.Generation
		stage.RegressionGuard = &api.RollbackRegressionGuard{Status: "passed", RouteGeneration: stage.Routing.Generation, ObserveAfter: &stage.StartedAt}
	}
	if !r.VerifiedProduction() {
		t.Fatal("matching regression decisions were rejected")
	}
	r.Routing = &api.RollbackRouting{Generation: full.RouteGeneration, Status: "applied",
		ExpectedGateways: 1, AcknowledgedGateways: 1, AppliedAt: &cutover}
	newTraffic := evidence(finish)
	newTraffic.RouteGeneration = full.RouteGeneration
	r.LiveTraffic = &newTraffic
	if r.VerifiedProduction() {
		t.Fatal("accepted probes from before the traffic evidence anchor")
	}
	r.LiveTraffic = &full
	r.Stages[1].RegressionGuard.RouteGeneration = 1
	if r.VerifiedProduction() {
		t.Fatal("accepted a decision from a different split")
	}
	r.Stages[1].RegressionGuard.RouteGeneration = 2
	r.Stages[1].RegressionGuard.ObserveAfter = &r.Stages[0].StartedAt
	if r.VerifiedProduction() {
		t.Fatal("accepted a decision from before the gateway acknowledgement")
	}
	r.Stages[1].RegressionGuard.ObserveAfter = &r.Stages[1].StartedAt
	stage := r.Stages[1]
	guard := *stage.RegressionGuard
	stage.RegressionGuard = &guard
	end := stage.Traffic.WindowStart.Add(6 * time.Minute)
	stage.Traffic.WindowEnd, stage.Traffic.CheckedAt, stage.Traffic.Deadline = &end, new(end.Add(time.Minute)), new(end.Add(2*time.Minute))
	stage.LastHealthyAt = stage.Traffic.CheckedAt
	guard.WindowStart, guard.WindowEnd = stage.Traffic.WindowStart, stage.Traffic.WindowEnd
	if r.PassedRollbackStage(stage) {
		t.Fatal("extended proof accepted without pinned intent")
	}
	r.TrafficWindowSeconds = api.RollbackExtendedTrafficWindowSeconds
	if !r.PassedRollbackStage(stage) || r.CheckedRequest().TrafficWindowSeconds != r.TrafficWindowSeconds {
		t.Fatal("matching extended proof rejected")
	}
	guard.WindowStart = new(guard.WindowStart.Add(time.Minute))
	if r.PassedRollbackStage(stage) {
		t.Fatal("extended comparison reused different absolute budget windows")
	}
	r.TrafficWindowSeconds = 0
	full.RouteGeneration = 0
	if r.VerifiedProduction() {
		t.Fatal("partial stages bypassed the final gateway barrier")
	}
}
