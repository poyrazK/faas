package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestCheckedRollbackLiveTrafficCLI(t *testing.T) {
	id := uuid.NewString()
	start := time.Now().UTC().Truncate(time.Minute).Add(-4 * time.Minute)
	finish, deadline := start.Add(time.Minute), start.Add(6*time.Minute)
	windowStart, windowEnd := start.Add(time.Minute), start.Add(3*time.Minute)
	checked := start.Add(4 * time.Minute)
	policy := api.DefaultDatabaseSwitchHealthPolicy()
	base := api.RollbackOperation{ID: id, AppID: "app", Scope: "default", TargetDeploymentID: checkTargetID, CurrentDeploymentID: checkCurrentID,
		Status: "preparing", CreatedAt: start, UpdatedAt: start, UndoOnLiveTrafficFailure: true, VerificationPaths: []string{"/ready"},
		Verification: &api.DatabaseSwitchVerification{Policy: policy}, LiveTraffic: &api.RollbackLiveTraffic{Status: "pending", MonitorRevision: 2}}
	polls, posts := 0, 0
	outcome := "passed"
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := json.NewEncoder(w).Encode
		op := base
		latency := strings.HasPrefix(outcome, "latency_")
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop":
			_ = write(api.AppResponse{ID: "app", Slug: "shop"})
		case "POST /v1/apps/shop/rollback":
			posts++
			polls = 0
			var req api.RollbackRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.Verify || !req.VerifyLiveTraffic || req.VerifyLatency != latency || !req.UndoOnLiveTrafficFailure || req.UndoOnHealthFailure {
				t.Errorf("request %+v", req)
			}
			op.LiveTraffic = &api.RollbackLiveTraffic{Status: "pending", MonitorRevision: 2, VerifyLatency: latency && outcome != "latency_legacy"}
			if outcome == "legacy" {
				op.LiveTraffic = nil
			}
			_ = write(api.DeploymentResponse{ID: checkTargetID, AppID: "app", Scope: "default", RollbackOperation: &op})
		case "GET /v1/apps/shop/rollbacks/" + id:
			polls++
			op.Status, op.AuditID, op.CompletedAt = "complete", "audit", &start
			run := api.DatabaseSwitchVerificationRun{ID: id, StartedAt: start, Status: "passed", FinishedAt: &finish, StableSince: &start, Rounds: 3, Successes: 3,
				Probes: []api.DatabaseSwitchProbe{{Path: "/ready", ObservedDeploymentID: checkTargetID, Status: api.PromotionServingVerified, HTTPStatus: 204, CheckedAt: finish}}}
			op.Verification = &api.DatabaseSwitchVerification{Policy: policy, Current: &run}
			g := &api.RollbackLiveTraffic{Status: "checking", MonitorRevision: 2, Deadline: &deadline, RouteGeneration: 7, ObserveAfter: &start}
			g.VerifyLatency = latency
			op.LiveTraffic = g
			if polls > 1 {
				g.Status, g.CheckedAt, g.WindowStart, g.WindowEnd = "passed", &checked, &windowStart, &windowEnd
				switch outcome {
				case "latency_pass", "latency_breach", "latency_missing", "latency_sparse", "latency_dropped":
					g.Method, g.Path, g.MaxP95MS = "POST", "/checkout", 500
					g.P95LatencyMS, g.LatencyRequests = []float64{350.5, 500}, []int64{140, 110}
					switch outcome {
					case "latency_breach":
						g.P95LatencyMS = []float64{650, 810}
						g.Status, g.Reason = "failed", "latency_budget_exceeded"
						run.Status, run.Code = "failed", "live_latency_violated"
						op.AutoUndoStatus, op.AutoUndoCode = "skipped", "no_confirmed_5xx"
					case "latency_missing":
						g.P95LatencyMS = nil
					case "latency_sparse":
						g.LatencyRequests[0] = 99
					case "latency_dropped":
						g.VerifyLatency = false
					}
				case "changed":
					g.MonitorRevision = 3
				case "incomplete":
					g.WindowEnd = nil
				case "failed":
					b := int64(500)
					g.Status, g.Reason, g.Method, g.Path, g.Max5xxRateBPS = "failed", "5xx_budget_exceeded", "POST", "/checkout", &b
					g.ServerErrors, g.Requests = []int64{3, 4}, []int64{30, 40}
					run.Status, run.Code = "failed", "live_traffic_violated"
					op.AutoUndoStatus, op.AutoUndoCode = "blocked", "auto_undo_traffic_not_confirmed"
				}
			}
			_ = write(op)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			w.WriteHeader(400)
		}
	})
	run := func(ok bool, want string, args ...string) {
		t.Helper()
		code, out, stderr := runSwitchCLI(t, serve, append([]string{"rollback"}, args...)...)
		if (code == 0) != ok || !strings.Contains(out+stderr, want) {
			t.Fatalf("%v exit %d: %s %s", args, code, out, stderr)
		}
	}
	run(false, "requires --verify", "shop", "--verify-live-traffic", "--last-healthy")
	run(false, "requires --verify-live-traffic", "shop", "--verify", "--undo-on-live-traffic-failure", "--last-healthy")
	flags := []string{"shop", "--to", checkTargetID, "--expected-current", checkCurrentID, "--verify", "--verify-live-traffic", "--undo-on-live-traffic-failure", "--wait", "--poll-interval", "1ms", "--timeout", "3s"}
	run(true, "Live traffic  passed", flags...)
	if polls != 2 || posts != 1 {
		t.Fatalf("polls %d submissions %d", polls, posts)
	}
	outcome = "changed"
	run(false, "different rollback", flags...)
	outcome = "incomplete"
	run(false, "unconfirmed", flags...)
	outcome = "failed"
	run(false, "3/30 and 4/40", flags...)
	run(true, "live_traffic_violated", "diagnose", "shop", "--operation", id, "--json")
	outcome = "legacy"
	run(false, "did not confirm live traffic verification", flags...)
	run(false, "--verify-latency requires --verify", "shop", "--verify-latency", "--last-healthy")
	flags[6] = "--verify-latency"
	outcome = "latency_pass"
	run(true, "350.5 ms (140 requests) and 500 ms (110 requests)", flags...)
	outcome = "latency_breach"
	run(false, "POST /checkout  p95 budget 500 ms", flags...)
	run(true, "live_latency_violated", "diagnose", "shop", "--operation", id, "--json")
	outcome = "latency_missing"
	run(false, "unconfirmed", flags...)
	outcome = "latency_sparse"
	run(false, "unconfirmed", flags...)
	outcome = "latency_dropped"
	run(false, "different rollback", flags...)
	outcome = "latency_legacy"
	run(false, "did not confirm live traffic verification", flags...)
}
