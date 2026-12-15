package mcpmanagement

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func watchHealthy(now time.Time) api.AppHealthResponse {
	return api.AppHealthResponse{Status: "healthy", LatestDeploymentID: "new", ServingDeploymentIDs: []string{"new"}, EvaluatedAt: now.Add(-time.Second).Format(time.RFC3339Nano), ValidForSeconds: 120}
}
func TestWatchRolloutCompletionEvidence(t *testing.T) {
	now := time.Now()
	for _, scenario := range []string{"request", "staged", "service", "handoff_missing", "gateway_pending", "aborted", "stale", "neighbor", "worker", "worker_draining", "build_running"} {
		t.Run(scenario, func(t *testing.T) {
			d := api.DeploymentResponse{ID: "new", Status: "live", TrafficPercent: 100, RolloutState: "complete"}
			out := watchRolloutResult{Mode: api.ExecutionModeRequest, CheckedAt: now, Live: true, Health: watchHealthy(now)}
			want := scenario == "request" || scenario == "service" || scenario == "worker"
			switch scenario {
			case "staged":
				d.TrafficPercent = 0
			case "service", "handoff_missing", "gateway_pending", "aborted":
				out.Mode = api.ExecutionModeService
				if scenario != "handoff_missing" {
					d.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{Action: "promote", CompletedAt: &now}
				}
				if scenario == "gateway_pending" {
					d.ServiceRolloutHandoff.MissingGateways = []string{"gateway"}
				}
				if scenario == "aborted" {
					d.ServiceRolloutHandoff.Action = "abort"
				}
			case "stale":
				out.Health.EvaluatedAt = now.Add(-time.Hour).Format(time.RFC3339Nano)
			case "neighbor":
				out.Health.ServingDeploymentIDs = []string{"old"}
			case "worker", "worker_draining":
				out.Mode = api.ExecutionModeWorker
				out.Health.Status = "unknown"
				out.Worker = &api.WorkerRolloutObservation{SelectedDeploymentID: "new", Running: 1, GenerationConverged: scenario == "worker"}
			case "build_running":
				out.Build = &api.BuildResponse{Status: "running"}
			}
			deriveRolloutWatch(&out, d)
			if out.Completed != want {
				t.Fatalf("completion=%v want=%v blockers=%v", out.Completed, want, out.Blockers)
			}
			if scenario == "worker" && out.Healthy {
				t.Fatal("worker residency implied health")
			}
		})
	}
}

func TestWatchRolloutBoundedReadAndCrossScope(t *testing.T) {
	f, cs, ctx := newReleaseFixture(t, false)
	start := time.Now()
	out := callTool(t, ctx, cs, "gregale_watch_rollout", map[string]any{"app": "alpha", "deployment_id": "release-base", "wait_seconds": 1}, false)
	if string(out["watch_timed_out"]) != "true" || string(out["completed"]) != "false" || time.Since(start) > 3*time.Second {
		t.Fatal("watch did not return bounded pending snapshot")
	}
	if f.writes != 0 {
		t.Fatal("watch changed customer intent")
	}
	f.mu.Lock()
	d := f.deployments["release-base"]
	d.Scope = "neighbor"
	f.deployments[d.ID] = d
	f.mu.Unlock()
	callTool(t, ctx, cs, "gregale_watch_rollout", map[string]any{"app": "alpha", "deployment_id": "release-base", "wait_seconds": 1}, true)
	callTool(t, ctx, cs, "gregale_watch_rollout", map[string]any{"app": "alpha", "deployment_id": "release-base", "wait_seconds": 46}, true)
}

func TestWatchWorkerCompletesResidencyOnly(t *testing.T) {
	f, cs, ctx := newReleaseFixture(t, true)
	f.app.Manifest.ExecutionMode = api.ExecutionModeWorker
	id := planID(t, callTool(t, ctx, cs, "gregale_plan_workload_rollout", workloadPlanArgs(), false))
	callTool(t, ctx, cs, "gregale_apply_workload_rollout", map[string]any{"plan_id": id}, false)
	out := callTool(t, ctx, cs, "gregale_watch_rollout", map[string]any{"app": "alpha", "deployment_id": "release-new", "wait_seconds": 1}, false)
	if string(out["completed"]) != "true" || string(out["healthy"]) != "false" {
		t.Fatal("residency was confused with workload health")
	}
	var worker api.WorkerRolloutObservation
	if json.Unmarshal(out["worker_observation"], &worker) != nil || worker.QueueProcessingConfirmed {
		t.Fatal("watch claimed queue completion")
	}
}

// Free plans have no per-app request telemetry, so health for a fully serving
// release stays "unknown". Only that exact shape ends the watch early; it is
// never completion.
func TestWatchRolloutPlanRestrictedRequestHealth(t *testing.T) {
	now := time.Now()
	restricted := api.AppHealthCheck{Code: "requests", Status: "unknown", Reason: "request_plan_restricted"}
	for _, tc := range []struct {
		name       string
		edit       func(*watchRolloutResult, *api.DeploymentResponse)
		unobserved bool
		blocker    string
	}{
		{name: "serving", unobserved: true, blocker: reasonRequestHealthPlanRestricted},
		{name: "staged", edit: func(_ *watchRolloutResult, d *api.DeploymentResponse) { d.TrafficPercent = 0 }, blocker: "serving_promotion_or_rollout_unconfirmed"},
		{name: "rollout_pending", edit: func(_ *watchRolloutResult, d *api.DeploymentResponse) { d.RolloutState = "in_progress" }, blocker: "serving_promotion_or_rollout_unconfirmed"},
		{name: "not_live", edit: func(o *watchRolloutResult, _ *api.DeploymentResponse) { o.Live = false }, blocker: "artifact_not_live"},
		{name: "stale", edit: func(o *watchRolloutResult, _ *api.DeploymentResponse) {
			o.Health.EvaluatedAt = now.Add(-time.Hour).Format(time.RFC3339Nano)
		}, blocker: "exact_deployment_health_unconfirmed"},
		{name: "neighbor", edit: func(o *watchRolloutResult, _ *api.DeploymentResponse) {
			o.Health.ServingDeploymentIDs = []string{"old"}
		}, blocker: "exact_deployment_health_unconfirmed"},
		{name: "split", edit: func(o *watchRolloutResult, _ *api.DeploymentResponse) {
			o.Health.ServingDeploymentIDs = []string{"new", "old"}
		}, blocker: "exact_deployment_health_unconfirmed"},
		{name: "readiness_unknown", edit: func(o *watchRolloutResult, _ *api.DeploymentResponse) {
			o.Health.Checks[1].Status = "unknown"
		}, blocker: "exact_deployment_health_unconfirmed"},
		{name: "warning", edit: func(o *watchRolloutResult, _ *api.DeploymentResponse) {
			o.Health.Checks = append(o.Health.Checks, api.AppHealthCheck{Code: "memory", Status: "warning"})
		}, blocker: "exact_deployment_health_unconfirmed"},
		{name: "other_request_reason", edit: func(o *watchRolloutResult, _ *api.DeploymentResponse) {
			o.Health.Checks[2].Reason = "request_evidence_unavailable"
		}, blocker: "exact_deployment_health_unconfirmed"},
		{name: "degraded", edit: func(o *watchRolloutResult, _ *api.DeploymentResponse) { o.Health.Status = "degraded" }, blocker: "exact_deployment_health_unconfirmed"},
		{name: "service", edit: func(o *watchRolloutResult, d *api.DeploymentResponse) {
			o.Mode = api.ExecutionModeService
			d.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{Action: "promote", CompletedAt: &now}
		}, blocker: reasonRequestHealthPlanRestricted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := api.DeploymentResponse{ID: "new", Status: "live", TrafficPercent: 100, RolloutState: "complete"}
			health := watchHealthy(now)
			health.Status = "unknown"
			health.Checks = []api.AppHealthCheck{{Code: "deployment", Status: "pass"}, {Code: "readiness", Status: "pass"}, restricted}
			out := watchRolloutResult{Mode: api.ExecutionModeRequest, CheckedAt: now, Live: true, Health: health, Blockers: []string{}}
			if tc.edit != nil {
				tc.edit(&out, &d)
			}
			deriveRolloutWatch(&out, d)
			if out.Completed || out.Healthy {
				t.Fatalf("plan-restricted health completed the rollout: %+v", out)
			}
			if out.RequestHealthUnobservable != tc.unobserved || !slices.Contains(out.Blockers, tc.blocker) {
				t.Fatalf("unobserved=%v blockers=%v want unobserved=%v blocker=%s", out.RequestHealthUnobservable, out.Blockers, tc.unobserved, tc.blocker)
			}
			if tc.unobserved && (len(out.Blockers) != 1 || out.NextRead != "gregale_get_health") {
				t.Fatalf("blockers=%v next=%s", out.Blockers, out.NextRead)
			}
		})
	}
}
