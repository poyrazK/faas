package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func comparedHealth(at time.Time, id string, count, errors int64) api.AppHealthResponse {
	h := recoveryHealthFixture(at, id, count, errors)
	h.ProjectID, h.EnvironmentID, h.Scope, h.LatestDeploymentID = "", "", "default", id
	return h
}

func TestReleaseComparisonReconnect(t *testing.T) {
	for _, mode := range []string{api.ExecutionModeRequest, api.ExecutionModeService} {
		t.Run(mode, func(t *testing.T) {
			f, _, _ := newReleaseFixture(t, true)
			f.app.Manifest.ExecutionMode = mode
			var errors atomic.Int64
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation %s %s", r.Method, r.URL.Path)
					w.WriteHeader(405)
					return
				}
				if r.URL.Path == "/v1/apps/alpha/health" {
					f.mu.Lock()
					id := f.current
					f.mu.Unlock()
					h := comparedHealth(time.Now().UTC(), id, 100, errors.Load())
					h.Summary = "do not store this text"
					if errors.Load() >= 5 {
						h.Status = "unhealthy"
					}
					_ = json.NewEncoder(w).Encode(h)
					return
				}
				f.serveHTTP(w, r)
			}))
			defer backend.Close()
			store, path, key := testStateStore(t)
			opts := Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetCore, ToolsetRelease}, planStore: store, planNamespace: "release-comparison"}
			_, manager, err := newManagementServer(api.NewClient(backend.URL, testToken), opts)
			if err != nil {
				t.Fatal(err)
			}
			action, tool := "deploy", "gregale_plan_rollback"
			if mode == api.ExecutionModeService {
				action, tool = "workload_rollout", "gregale_plan_workload_rollout"
			}
			p, err := manager.captureScopedPlan(context.Background(), "alpha", "", "", "inspect release", action)
			if err != nil || p.RequestBaseline == nil || !p.RequestBaseline.Healthy || p.RequestBaseline.Requests.RequestCount != 100 {
				t.Fatalf("missing previous sample at plan time: %v, %v", p, err)
			}
			// Model a review and a completed release in the past without sleeping
			// for the production observation window.
			then := time.Now().UTC().Add(-8 * time.Minute)
			p.RequestBaseline = p.captureReleaseBaseline(comparedHealth(then, "release-base", 100, 1), then)
			complete := then.Add(time.Minute)
			d := api.DeploymentResponse{AppID: "app-one", ID: "release-new", Scope: "default", Status: "live", Kind: "image", TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &complete, PromotedAt: &complete}
			if mode == api.ExecutionModeService {
				d.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{Action: "promote", Phase: "complete", CompletedAt: &complete}
			}
			p.attempted, p.Image, p.result = true, testImage, &d
			if _, err := manager.savePlan(p); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := OpenStateStore(path, key)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			opts.planStore = reopened
			f.mu.Lock()
			f.current, f.latest = d.ID, d.ID
			f.deployments[d.ID] = d
			f.deployments["release-base"] = api.DeploymentResponse{ID: "release-base", AppID: "app-one", Status: "superseded", Kind: "image", Scope: "default", ImageDigest: testImage}
			f.mu.Unlock()
			session, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
			verify := func(status string) releaseComparison {
				t.Helper()
				out := callTool(t, ctx, session, "gregale_verify_plan", map[string]string{"plan_id": p.ID}, false)
				verificationOf(t, out, status)
				if strings.Contains(string(out["release_comparison"]), "do not store") {
					t.Fatal("health text leaked into comparison")
				}
				return decodeField[releaseComparison](t, out, "release_comparison")
			}
			c := verify("verified")
			if c.Verdict != "below_threshold" || c.Recommendation != "keep" || c.RateChange == nil || *c.RateChange != -1 || c.Baseline == nil || c.Baseline.Requests.ServerErrors != 1 || c.Review != nil {
				t.Fatalf("reconnected comparison: %+v", c)
			}
			// Readiness can finish before a complete candidate window. A new
			// promotion of the same ID must restart the observation clock.
			again := time.Now().UTC()
			repromoted := d
			repromoted.PromotedAt = &again
			f.mu.Lock()
			f.deployments[d.ID] = repromoted
			f.mu.Unlock()
			early := verify("verified")
			if early.Next == nil || early.Next.Tool != "gregale_verify_plan" || early.Next.Arguments["plan_id"] != p.ID || early.Next.AfterSeconds == nil || early.Review != nil {
				t.Fatalf("retry omitted or changed the plan: %+v", early)
			}
			f.mu.Lock()
			f.deployments[d.ID] = d
			f.mu.Unlock()
			errors.Store(12)
			c = verify("pending")
			if c.Verdict != "regressed" || c.Recommendation != "review_rollback" || c.RateChange == nil || *c.RateChange != 11 || c.Review == nil || c.Review.Tool != tool || !slices.Equal(c.Review.RequiredInputs, []string{"reason"}) {
				t.Fatalf("regression: %+v", c)
			}
			if c.Review.Status != "available" {
				t.Fatalf("review tool unavailable: %+v", c.Review)
			}
			input := c.Review.PinnedArguments
			if input["expected_app_id"] != "app-one" || input["expected_current_deployment_id"] != d.ID || input["reason"] != "" {
				t.Fatalf("missing rollback guard: %v", input)
			}
			input["reason"] = "Review high error rate"
			review := callTool(t, ctx, session, tool, input, false)
			if string(review["target_deployment_id"]) != `"release-base"` {
				t.Fatalf("wrong rollback target %s", review["target_deployment_id"])
			}
			f.mu.Lock()
			f.current, f.latest = "release-later", "release-later"
			f.mu.Unlock()
			changed := callTool(t, ctx, session, tool, input, true)
			if string(changed["code"]) != `"rollback_current_changed"` {
				t.Fatalf("changed release error: %s", changed["code"])
			}
			if c = verify("pending"); c.Review != nil || c.Reason != "release_changed" {
				t.Fatalf("old plan suggested a rollback after replacement: %+v", c)
			}
		})
	}
}

func TestReleaseComparisonStages(t *testing.T) {
	const previous = "5b417b8e-6e1d-4901-b86e-cb5366eab263"
	const candidate = "1cd9a05b-07f9-4c42-ab02-07d71b5e7be2"
	var scenario atomic.Value
	scenario.Store("passed")
	f, _, _ := newReleaseFixture(t, true)
	f.mu.Lock()
	f.current, f.latest = previous, candidate
	f.deployments[candidate] = api.DeploymentResponse{ID: candidate, AppID: "app-one", Scope: "default", Status: "live", TrafficPercent: 0}
	f.mu.Unlock()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected active request %s", r.Method)
			w.WriteHeader(405)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/alpha/health":
			h := comparedHealth(time.Now().UTC(), previous, 100, 2)
			h.LatestDeploymentID = candidate
			_ = json.NewEncoder(w).Encode(h)
		case "/v1/deployments/" + candidate + "/timeline":
			e := &api.ReleaseEvidence{App: "alpha", AppID: "app-one", ApprovalState: api.ReleaseApprovalStateNotRequired,
				Staging:        &api.ReleaseStagingEvidence{Status: "verified", HTTPStatus: 200, Path: "/ready"},
				CurrentTraffic: &api.ReleaseTrafficSnapshot{ObservedAt: time.Now().UTC(), Deployments: []api.ReleaseTrafficDeployment{{DeploymentID: previous, TrafficPercent: 100}}},
				NextAction:     &api.ReleaseNextAction{Kind: api.ReleaseActionReviewPromotion, TargetDeploymentID: candidate, ExpectedCurrentDeploymentID: previous, Message: "untrusted staging message"}}
			switch scenario.Load().(string) {
			case "changed":
				e.NextAction.ExpectedCurrentDeploymentID = "another"
			case "missing":
				e.Staging = nil
			case "failed":
				e.Staging.Status = "failed"
			case "approval":
				e.ApprovalState = api.ReleaseApprovalStateWaiting
			case "stale":
				e.CurrentTraffic.ObservedAt = time.Now().Add(-time.Hour)
			case "foreign":
				e.AppID = "foreign"
			}
			_ = json.NewEncoder(w).Encode(api.ReleaseTimeline{App: "alpha", DeploymentID: candidate, Scope: "default", Status: "live", TrafficPercent: 0, Evidence: e})
		default:
			f.serveHTTP(w, r)
		}
	}))
	defer backend.Close()
	session, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetCore, ToolsetRelease}}, "2026-07-28")
	plan := callTool(t, ctx, session, "gregale_plan_promotion", planPromotionArgs{App: "alpha", DeploymentID: candidate, Reason: "Review staged candidate"}, false)
	for _, state := range []string{"passed", "changed", "missing", "failed", "approval", "stale", "foreign"} {
		t.Run(state, func(t *testing.T) {
			scenario.Store(state)
			out := callTool(t, ctx, session, "gregale_verify_plan", map[string]string{"plan_id": planID(t, plan)}, false)
			verificationOf(t, out, "blocked")
			c := decodeField[releaseComparison](t, out, "release_comparison")
			if c.Candidate != nil || c.RateChange != nil || strings.Contains(string(out["release_comparison"]), "untrusted") {
				t.Fatal("staging used predecessor traffic or returned untrusted text")
			}
			if state == "passed" {
				if c.Verdict != "staged" || c.Recommendation != "review_promotion" || c.Review == nil || c.Review.Tool != "gregale_plan_promotion" || c.Review.PinnedArguments["deployment_id"] != candidate {
					t.Fatalf("review: %+v", c)
				}
				return
			}
			if c.Review != nil || c.Recommendation != "hold" || state == "failed" && c.Verdict != "failed" {
				t.Fatalf("unverified promotion: %+v", c)
			}
		})
	}
}

func TestReleaseComparisonObservationGuards(t *testing.T) {
	f, _, _ := newReleaseFixture(t, true)
	server := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	defer server.Close()
	_, m, err := newManagementServer(api.NewClient(server.URL, testToken), Options{APIBase: server.URL, Token: testToken, Toolsets: []string{ToolsetRelease}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	then := now.Add(-10 * time.Minute)
	full := then.Add(time.Minute)
	f.mu.Lock()
	f.deployments["release-base"] = api.DeploymentResponse{ID: "release-base", AppID: "app-one", Scope: "default", Status: "superseded"}
	f.mu.Unlock()
	for _, tc := range []struct{ name, reason string }{
		{"restricted catalog", "new_5xx_threshold_breach"},
		{"later promotion", "post_release_window_pending"},
		{"late handoff", "post_release_window_pending"},
		{"too late", "window_exceeds_plan_lifetime"},
		{"low baseline", "insufficient_baseline_traffic"},
		{"low candidate", "insufficient_candidate_traffic"},
		{"no baseline", "baseline_unavailable"},
		{"different baseline", "baseline_unavailable"},
		{"both failing", "both_error_rates_elevated"},
		{"unhealthy predecessor", "predecessor_health_unconfirmed"},
		{"few errors", "insufficient_error_samples"},
		{"stale metrics", "candidate_requests_unavailable"},
		{"split", "candidate_health_unconfirmed"},
		{"other metrics", "candidate_requests_unavailable"},
		{"before baseline", "observation_order_unconfirmed"},
		{"native handoff pending", "service_handoff_unconfirmed"},
		{"wrong scope", "serving_period_unconfirmed"},
		{"changed", "release_changed"},
		{"canary", "rollout_incomplete"},
		{"protected", "environment_recovery_required"},
		{"unusable service target", "retained_artifact_unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obs := observeRecoveryRequests(comparedHealth(then, "release-base", 100, 1), then)
			target := verificationTarget{planID: "original-plan", previousID: "release-base", deploymentID: "release-new", app: "alpha", appID: "app-one", scope: "default", releaseMode: api.ExecutionModeRequest, baseline: &releaseBaseline{Healthy: true, Requests: *obs}, expiresAt: now.Add(15 * time.Minute)}
			d := api.DeploymentResponse{ID: "release-new", AppID: "app-one", Scope: "default", Status: "live", TrafficPercent: 100, RolloutState: "complete", RolloutCompletedAt: &full}
			out := watchRolloutResult{AppID: "app-one", Scope: "default", Mode: target.releaseMode, Live: true, CheckedAt: now, Health: comparedHealth(now, d.ID, 100, 9)}
			b := &target.baseline.Requests
			switch tc.name {
			case "later promotion", "too late":
				d.PromotedAt = &now
				if tc.name == "too late" {
					target.expiresAt = now.Add(time.Minute)
				}
			case "late handoff", "native handoff pending":
				out.Mode, target.releaseMode = api.ExecutionModeService, api.ExecutionModeService
				if tc.name == "late handoff" {
					d.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{Action: "promote", Phase: "complete", CompletedAt: &now}
				}
			case "low baseline":
				b.RequestCount = 10
			case "low candidate":
				out.Health.Requests.RequestCount = 20
			case "no baseline":
				target.baseline = nil
			case "different baseline":
				b.ServingDeploymentIDs = []string{"neighbor"}
			case "both failing":
				b.ServerErrors = 8
			case "unhealthy predecessor":
				target.baseline.Healthy = false
			case "few errors":
				out.Health.Requests.ServerErrors = 3
				out.Health.Requests.RequestCount = 50
			case "stale metrics":
				out.Health.MetricsAsOf = then.Format(time.RFC3339Nano)
			case "split":
				out.Health.ServingDeploymentIDs = []string{"release-base", d.ID}
			case "other metrics":
				out.Health.Requests.DeploymentIDs = []string{"neighbor"}
			case "before baseline":
				at := then.Add(-time.Minute)
				d.RolloutCompletedAt = &at
			case "wrong scope":
				d.Scope = "staging"
			case "changed":
				out.Health.LatestDeploymentID = "later"
			case "canary":
				d.TrafficPercent = 10
			case "protected":
				out.protected = true
			case "unusable service target":
				out.Mode, target.releaseMode = api.ExecutionModeService, api.ExecutionModeService
				d.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{Action: "promote", Phase: "complete", CompletedAt: &full}
			}
			out.Deployment = projectDeployment(d)
			f.mu.Lock()
			f.deployments[d.ID] = d
			f.mu.Unlock()
			got := m.compareVerifiedRelease(context.Background(), target, out)
			if got == nil || got.Reason != tc.reason {
				t.Fatalf("want %s, got %+v", tc.reason, got)
			}
			if tc.reason == "post_release_window_pending" && (got.RetryAt == nil || !got.RetryAt.Equal(appRecoveryWindowEnd(now, api.AppHealthMetricsWindow)) || got.Candidate != nil || got.RateChange != nil) {
				t.Fatalf("incomplete sample was graded or retry lost: %+v", got)
			}
			if got.RetryAt != nil {
				if got.Next == nil || got.Next.Tool != "gregale_verify_plan" || got.Next.Arguments["plan_id"] != target.planID || got.Next.AfterSeconds == nil || *got.Next.AfterSeconds <= 0 {
					t.Fatalf("retry must use the original plan after the sample window: %+v", got.Next)
				}
			} else if got.Next != nil {
				t.Fatalf("unexpected retry: %+v", got.Next)
			}
			if tc.name == "restricted catalog" {
				if got.Review == nil || got.Review.Status != "select_core" || got.Review.Tool != "gregale_plan_rollback" {
					t.Fatalf("toolset selection: %+v", got.Review)
				}
			} else if got.Review != nil {
				t.Fatalf("review attached to weak evidence: %+v", got)
			}
		})
	}
}

func TestReleaseComparisonNativeWatch(t *testing.T) {
	now := time.Now().UTC()
	target := verificationTarget{deploymentID: "release-new", previousID: "5b417b8e-6e1d-4901-b86e-cb5366eab263", releaseMode: api.ExecutionModeRequest}
	for _, tc := range []struct{ rule, skip, reason string }{
		{api.RolloutRuleAbortPostReleaseP95, "", "native_rollback_requested"},
		{api.RolloutRuleAbortPostRelease5xx, api.RollbackSkippedFailed, "native_rollback_failed"},
		{api.RolloutRuleAbortPostReleaseGate, api.CodeRollbackCrossesRelease, "native_rollback_skipped"},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			decision := &api.RolloutDecision{Rule: tc.rule, Kind: api.RolloutDecisionAbort, StableDeploymentID: target.previousID, Summary: "untrusted note",
				TrafficPercent: 100, DecidedAt: now.Format(time.RFC3339Nano), WindowStart: now.Add(-time.Minute).Format(time.RFC3339Nano), WindowEnd: now.Format(time.RFC3339Nano),
				Candidate: &api.RolloutDecisionSample{Requests: 120, P95LatencyMS: 450}, Stable: &api.RolloutDecisionSample{Requests: 100, P95LatencyMS: 80}, RollbackSkipped: tc.skip}
			out := watchRolloutResult{Mode: target.releaseMode, Completed: true, CheckedAt: now, rolloutDecision: decision}
			m := &management{}
			c := m.compareVerifiedRelease(context.Background(), target, out)
			if c.Verdict != "regressed" || c.Reason != tc.reason || c.Recommendation != "inspect" || c.Review != nil || c.NativeWatch == nil || c.NativeWatch.Candidate.P95LatencyMS != 450 {
				t.Fatalf("native decision: %+v", c)
			}
			if raw, _ := json.Marshal(c); strings.Contains(string(raw), "untrusted") {
				t.Fatal("native text leaked")
			}
			decision.StableDeploymentID = "1cd9a05b-07f9-4c42-ab02-07d71b5e7be2"
			if c = m.compareVerifiedRelease(context.Background(), target, out); c.Verdict != "inconclusive" || c.NativeWatch != nil || c.Review != nil {
				t.Fatal("accepted a different predecessor")
			}
		})
	}
}
