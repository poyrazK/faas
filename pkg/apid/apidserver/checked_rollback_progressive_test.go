package apidserver

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Exercise the real worker with the deployment weights supplied by the
// fixture. The PostgreSQL tests cover durable routing and telemetry reads.
type stagedRollbackStore struct {
	*appRollbackTrafficStore
	target, current string
	got             []api.DatabaseSwitchProbe
}

func (s *stagedRollbackStore) DeploymentByID(ctx context.Context, id string) (state.Deployment, error) {
	d, err := s.MemStore.DeploymentByID(ctx, id)
	if id == s.target {
		d.Status, d.TrafficPercent = state.DeployLive, 10
	} else if id == s.current {
		d.TrafficPercent = 90
	}
	return d, err
}

func (s *stagedRollbackStore) CommitRollbackStage(_ context.Context, op api.RollbackOperation, probes []api.DatabaseSwitchProbe) (api.RollbackOperation, error) {
	s.got = probes
	return op, nil
}

func TestCheckedRollbackProgressiveWorker(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	target, current := deploy(), deploy()
	store := &stagedRollbackStore{appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store}, target: target.ID, current: current.ID}
	e.s.store = store
	status := 204
	e.s.WithRouteProbes(preparedRollbackSender{check: func(slug, id, token, method, path string) (int, bool, error) {
		if slug != app.Slug || id != target.ID || token == "" || method != "GET" || path != "/ready" {
			t.Fatal("wrong target probe")
		}
		return status, true, nil
	}})
	req := api.RollbackRequest{TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, GuardRegressions: true}
	if p := e.s.requireRollbackHealth(app, &req); p == nil || p.Status != 400 {
		t.Fatalf("accepted a guard without progressive routing: %v", p)
	}
	req.Progressive = true
	unguarded := req
	unguarded.GuardRegressions, unguarded.TrafficWindowSeconds = false, api.RollbackExtendedTrafficWindowSeconds
	if p := e.s.requireRollbackHealth(app, &unguarded); p == nil || p.Status != 400 {
		t.Fatalf("accepted extended traffic windows without the guard: %v", p)
	}
	unguarded.TrafficWindowSeconds, unguarded.UndoOnLatencyFailure = 0, true
	if p := e.s.requireRollbackHealth(app, &unguarded); p == nil || p.Status != 400 {
		t.Fatalf("accepted latency undo without the guard: %v", p)
	}
	req.TrafficWindowSeconds = api.RollbackExtendedTrafficWindowSeconds
	if p := e.s.requireRollbackHealth(app, &req); p != nil || !req.Verify || !req.VerifyBeforeCutover || !req.VerifyLiveTraffic ||
		!req.VerifyLatency || !req.GuardRegressions || req.UndoOnLiveTrafficFailure || req.UndoOnHealthFailure || req.UndoOnLatencyFailure {
		t.Fatalf("intent %+v %v", req, p)
	}
	req.UndoOnLatencyFailure = true
	if p := e.s.requireRollbackHealth(app, &req); p != nil {
		t.Fatalf("rejected guarded latency undo: %v", p)
	}
	service := app
	service.Manifest.ExecutionMode = api.ExecutionModeService
	if p := e.s.requireRollbackHealth(service, &req); p == nil || p.Status != 400 {
		t.Fatalf("service mode %v", p)
	}
	start := time.Now().UTC().Add(-time.Minute)
	deadline := start.Add(5 * time.Minute)
	op := api.RollbackOperation{ID: "staged", Progressive: true, Status: "ready", AppID: app.ID, TargetDeploymentID: target.ID, CurrentDeploymentID: current.ID,
		CreatedAt: start, Scope: api.DefaultEnvScope, VerificationPaths: []string{"/ready"}, Verification: &api.DatabaseSwitchVerification{Policy: *req.HealthPolicy},
		PreCutoverHealth: &api.RollbackPreCutoverHealth{Status: "passed", StartedAt: &start, CheckedAt: &start, Probes: []api.DatabaseSwitchProbe{{Path: "/ready", Status: api.PromotionServingVerified, ObservedDeploymentID: target.ID, HTTPStatus: 204, CheckedAt: start}}},
		LiveTraffic:      &api.RollbackLiveTraffic{Status: "pending", VerifyLatency: true, MonitorRevision: 1},
		Stages:           []api.RollbackStage{{TrafficPercent: 10, StartedAt: start, Traffic: api.RollbackLiveTraffic{Deadline: &deadline}}}}
	if st, code, _, err := e.s.checkedRollbackCheck(t.Context(), op); err != nil || st != "" || code != "" || store.got != nil {
		t.Fatalf("probed before gateway acknowledgement: %s %s %v %+v", st, code, err, store.got)
	}
	op.Stages[0].Routing = &api.RollbackRouting{Generation: 1, Status: "applied", ExpectedGateways: 2, AcknowledgedGateways: 2, AppliedAt: &start}
	if st, code, _, err := e.s.checkedRollbackCheck(t.Context(), op); err != nil || st != "" || !op.ValidStageProbes(store.got, time.Now()) {
		t.Fatalf("stage %s %s %v %+v", st, code, err, store.got)
	}
	store.got = nil
	status = 503
	if st, code, _, err := e.s.checkedRollbackCheck(t.Context(), op); err != nil || st != "failed" || code != "rollback_stage_health_failed" || store.got != nil {
		t.Fatalf("failed probe %s %s %v", st, code, err)
	}
	op.Stages[0].Traffic.Deadline = new(time.Now().Add(-time.Second))
	op.Stages[0].Traffic.Status = "passed"
	op.Stages[0].RegressionGuard = &api.RollbackRegressionGuard{Status: "checking", Reason: "insufficient_requests"}
	if st, code, _, err := e.s.checkedRollbackCheck(t.Context(), op); err != nil || st != "failed" || code != "rollback_stage_regression_timeout" {
		t.Fatalf("comparison timeout: %s %s %v", st, code, err)
	}
}
