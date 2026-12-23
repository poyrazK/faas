package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type incidentRollbackFixture struct {
	*releaseFixture
	backend            *httptest.Server
	opts               Options
	finding, completed time.Time
	receipt            atomic.Pointer[api.RollbackOperation]
	writes, reads      atomic.Int32
	requests, failures atomic.Int64
	missing            atomic.Bool
}

func newIncidentRollbackFixture(t *testing.T) *incidentRollbackFixture {
	return newIncidentRollbackFixtureAt(t, time.Now(), false)
}

func newIncidentRollbackFixtureAt(t *testing.T, now time.Time, compareRollout bool) *incidentRollbackFixture {
	t.Helper()
	release := newReleaseFixtureData()
	store, _, _ := testStateStore(t)
	route := api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
	end := api.DebugRouteClientWindowEnd(now)
	f := &incidentRollbackFixture{releaseFixture: release, finding: end.Add(-20 * time.Minute), completed: end.Add(-8 * time.Minute)}
	f.backend = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/alpha/rollback":
			f.writes.Add(1)
			var req api.RollbackRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.TargetDeploymentID == nil || req.ExpectedCurrentDeploymentID == nil {
				t.Error("missing checked rollback request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.receipt.Store(&api.RollbackOperation{
				ID: uuid.MustParse(r.Header.Get(api.RollbackAttemptHeader)).String(), AppID: "app-one", Scope: "default",
				TargetDeploymentID: *req.TargetDeploymentID, CurrentDeploymentID: *req.ExpectedCurrentDeploymentID,
				Reason: req.Reason, Status: "preparing", CreatedAt: f.completed.Add(-time.Minute),
			})
			api.WriteProblem(w, api.ErrCapacity("reply lost after acceptance"))
		case r.Method != http.MethodGet:
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
		case strings.HasPrefix(r.URL.Path, "/v1/apps/alpha/rollbacks/"):
			f.reads.Add(1)
			op := f.receipt.Load()
			if op == nil || !strings.HasSuffix(r.URL.Path, "/"+op.ID) || r.Header.Get(api.RollbackAttemptHeader) != "" {
				t.Error("verification did not read the original operation")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if f.missing.Load() {
				api.WriteProblem(w, api.NewProblem(404, "not_found", "Not found", "receipt not available"))
				return
			}
			_ = enc.Encode(op)
		case r.URL.Path == "/v1/apps/alpha/debug/requests/route-recovery":
			q := r.URL.Query()
			until, err := time.Parse(time.RFC3339, q.Get("until"))
			if err != nil || q.Get("method") != route.Method || q.Get("path") != route.Path || q.Get("environment") != "" {
				t.Errorf("route changed: %s", r.URL)
			}
			ev := api.DebugRouteRecoveryEvidence{AppID: "app-one", Scope: "default", Route: route, Coverage: "observed_only",
				WindowStart: until.Add(-api.AppHealthMetricsWindow), WindowEnd: until,
				ServingDeploymentIDs: []string{"release-old"}, RequestCount: f.requests.Load(), ServerErrors: f.failures.Load()}
			if until.Equal(f.finding) {
				ev.ServingDeploymentIDs, ev.RequestCount, ev.ServerErrors = []string{"release-base"}, 100, 15
				// Give the mutation suite a comparable predecessor before it
				// asks clients to consider the checked rollback.
				if compareRollout {
					ev.RolloutComparison = rolloutComparisonFixture(until, "release-base")
					ev.RolloutComparison.Before.DeploymentID = "release-old"
				}
			}
			_ = enc.Encode(ev)
		case r.URL.Path == "/v1/apps/alpha/health" && f.receipt.Load() != nil:
			health := recoveryHealthFixture(time.Now().UTC(), "release-old", 10000, 0)
			health.Scope, health.ProjectID, health.EnvironmentID = "default", "", ""
			_ = enc.Encode(health)
		default:
			f.releaseFixture.serveHTTP(w, r)
		}
	}))
	t.Cleanup(f.backend.Close)
	f.opts = Options{APIBase: f.backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetCore, ToolsetDiagnose},
		planStore: store, planNamespace: "incident-rollback"}

	return f
}

func (f *incidentRollbackFixture) selection() map[string]any {
	return map[string]any{
		"app": "alpha", "route": "POST /checkout", "window_end": f.finding.Format(time.RFC3339), "serving_deployment_ids": []string{"release-base"},
	}
}

func (f *incidentRollbackFixture) complete() {
	f.mu.Lock()
	d := f.deployments["release-old"]
	d.Status, d.TrafficPercent, d.PromotedAt = "live", 100, &f.completed
	f.deployments[d.ID], f.current = d, d.ID
	f.mu.Unlock()
	op := *f.receipt.Load()
	op.Status, op.CompletedAt, op.AuditID = "complete", &f.completed, "audit-one"
	f.receipt.Store(&op)
}

func TestIncidentRollbackRecoveryAfterLostReply(t *testing.T) {
	f := newIncidentRollbackFixture(t)
	cs, ctx := connectConfiguredTestServer(t, f.backend, f.opts, "2026-07-28")
	capture := callTool(t, ctx, cs, "gregale_get_scoped_incident_bundle", f.selection(), false)
	var review incidentRollbackReview
	if json.Unmarshal(capture["rollback_review"], &review) != nil || review.Status != "available" ||
		review.PinnedArguments["app"] != "alpha" || review.PinnedArguments["expected_app_id"] != "app-one" ||
		review.PinnedArguments["expected_current_deployment_id"] != "release-base" || len(review.PinnedArguments) != 3 ||
		review.InspectTargets == nil || review.ApplyAfterApproval != "gregale_apply_rollback" {
		t.Fatalf("missing incident review: %s", capture)
	}
	args := review.PinnedArguments
	args["target_deployment_id"], args["reason"] = "release-old", "restore reviewed release"
	plan := callTool(t, ctx, cs, review.Tool, args, false)
	apply := decodeField[savedPlanReference](t, plan, "apply_if_approved")
	inputs, ok := apply.Arguments.(map[string]any)
	if !ok || apply.Tool != review.ApplyAfterApproval || len(inputs) != 1 || inputs["plan_id"] != planID(t, plan) {
		t.Fatalf("expected only the exact reviewed plan ID: %s", plan["apply_if_approved"])
	}
	var continuation reviewToolInputs
	if json.Unmarshal(plan["verify_after_apply"], &continuation) != nil || continuation.Status != "available" ||
		continuation.Tool != "gregale_verify_incident_recovery" || len(continuation.RequiredInputs) != 1 || continuation.RequiredInputs[0] != "baseline" {
		t.Fatalf("missing verification inputs: %s", plan)
	}
	verify := map[string]any{"baseline": capture["verification_baseline"]}
	for name, value := range continuation.PinnedArguments {
		verify[name] = value
	}
	if code := toolCode(t, callTool(t, ctx, cs, continuation.Tool, verify, true)); code != "rollback_attempt_unavailable" || f.writes.Load() != 0 || f.reads.Load() != 0 {
		t.Fatalf("review should be inert, code=%s writes=%d reads=%d", code, f.writes.Load(), f.reads.Load())
	}
	// Only the explicit apply can send a rollback. Its response is lost.
	callTool(t, ctx, cs, apply.Tool, apply.Arguments, true)
	if f.writes.Load() != 1 || f.receipt.Load() == nil {
		t.Fatal("expected one checked rollback")
	}
	// Reconnect with the same journal and use only the captured baseline and plan ID.
	cs, ctx = connectConfiguredTestServer(t, f.backend, f.opts, "2025-11-25")
	check := func(verdict, reason string) {
		t.Helper()
		before := f.reads.Load()
		result := callTool(t, ctx, cs, continuation.Tool, verify, false)
		if string(result["verdict"]) != `"`+verdict+`"` || string(result["reason"]) != `"`+reason+`"` ||
			string(result["rollback_plan_id"]) != string(plan["plan_id"]) || f.reads.Load() != before+1 || f.writes.Load() != 1 {
			t.Fatalf("want %s / %s from one read, got %s", verdict, reason, result)
		}
		if verdict == "inconclusive" {
			var next Recovery
			if json.Unmarshal(result["next"], &next) != nil || next.Tool != continuation.Tool || !next.ReuseInputs || result["retry_at"] == nil {
				t.Fatalf("missing read-only retry: %s", result)
			}
		}
	}
	f.missing.Store(true)
	check("inconclusive", "rollback_operation_unavailable")
	f.missing.Store(false)
	check("inconclusive", "rollback_pending")
	f.complete()
	f.requests.Store(3)
	check("inconclusive", "insufficient_traffic")
	f.requests.Store(100)
	f.failures.Store(12)
	check("still_failing", "http_5xx_threshold_met")
	f.failures.Store(0)
	check("recovered", "http_5xx_below_threshold")
	changed := *f.receipt.Load()
	changed.Reason = "different request"
	f.receipt.Store(&changed)
	if code := toolCode(t, callTool(t, ctx, cs, continuation.Tool, verify, true)); code != "rollback_scope_mismatch" || f.writes.Load() != 1 {
		t.Fatalf("changed native request accepted: %s", code)
	}
}

func TestIncidentRollbackApplyRequiresDefaultWrite(t *testing.T) {
	for _, namedOnly := range []bool{false, true} {
		f := newIncidentRollbackFixture(t)
		f.opts.AllowWrites = namedOnly
		if namedOnly {
			f.opts.Environments = &EnvironmentConsent{DefaultWrite: false}
		}
		cs, ctx := connectConfiguredTestServer(t, f.backend, f.opts, "2026-07-28")
		plan := callTool(t, ctx, cs, "gregale_plan_rollback", planRollbackArgs{
			App: "alpha", ExpectedAppID: "app-one", ExpectedCurrentDeploymentID: "release-base",
			TargetDeploymentID: "release-old", Reason: "review a retained release",
		}, false)
		if plan["apply_if_approved"] != nil || plan["verify_after_apply"] == nil || f.writes.Load() != 0 {
			t.Fatalf("unexpected review on restricted connection namedOnly=%t: %s", namedOnly, plan)
		}
	}
}

func TestIncidentRollbackReviewGuards(t *testing.T) {
	f, cs, ctx := newReleaseFixture(t, true)
	args := planRollbackArgs{App: "alpha", ExpectedAppID: "app-one", ExpectedCurrentDeploymentID: "release-base",
		TargetDeploymentID: "release-old", Reason: "review a retained release"}
	reject := func(input planRollbackArgs, want string) {
		t.Helper()
		if got := toolCode(t, callTool(t, ctx, cs, "gregale_plan_rollback", input, true)); got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
	changed := args
	changed.ExpectedCurrentDeploymentID = ""
	reject(changed, "invalid_argument")
	changed = args
	changed.ExpectedAppID = "former-app"
	reject(changed, "baseline_scope_changed")
	changed = args
	changed.ExpectedCurrentDeploymentID = "different-release"
	reject(changed, "rollback_current_changed")
	f.mu.Lock()
	target := f.deployments[args.TargetDeploymentID]
	target.ID = "unreviewed"
	f.deployments[args.TargetDeploymentID] = target
	f.mu.Unlock()
	reject(args, "invalid_target")
}

func TestIncidentRollbackPlanScopeAndConsent(t *testing.T) {
	m, id, op := rollbackOutcomeFixture(t)
	now := time.Now().UTC().Add(-time.Minute)
	request := func() verifyRecoveryArgs {
		return verifyRecoveryArgs{appArgs: appArgs{App: "alpha"}, RollbackPlanID: id, Baseline: recoveryBaseline{
			App: "alpha", AppID: op.AppID, Scope: "default",
			Observation: &recoveryObservation{EvaluatedAt: now, MetricsAsOf: now, ServingDeploymentIDs: []string{op.CurrentDeploymentID},
				WindowSeconds: 300, RequestCount: 100, ServerErrors: 10},
		}}
	}
	for name, alter := range map[string]func(*verifyRecoveryArgs){
		"after":     func(a *verifyRecoveryArgs) { a.After = now.Format(time.RFC3339) },
		"operation": func(a *verifyRecoveryArgs) { a.RollbackOperationID = op.ID },
		"rollout": func(a *verifyRecoveryArgs) {
			a.ExpectedRollout = &RecoveryRolloutReference{DeploymentID: op.TargetDeploymentID, CompletedAt: now}
		},
		"other app":        func(a *verifyRecoveryArgs) { a.Baseline.AppID = "former-app" },
		"other deployment": func(a *verifyRecoveryArgs) { a.Baseline.Observation.ServingDeploymentIDs = []string{"different"} },
		"split":            func(a *verifyRecoveryArgs) { a.Baseline.Observation.ServingDeploymentIDs = []string{"one", "two"} },
		"named": func(a *verifyRecoveryArgs) {
			a.Project, a.Environment = "project", "staging"
			a.Baseline.ProjectID, a.Baseline.EnvironmentID, a.Baseline.Scope = "proj", "env", "staging"
		},
	} {
		t.Run(name, func(t *testing.T) {
			input := request()
			alter(&input)
			if _, err := m.verifyIncidentRecovery(t.Context(), input); err == nil {
				t.Fatal("unexpected verification for unrelated baseline or conflicting change sources")
			}
		})
	}
	m.plans[id].ExpiresAt = now
	if err := m.persistPlans(); err != nil {
		t.Fatal(err)
	}
	read, err := m.verifyRecovery(t.Context(), request())
	if err != nil || read.value.(*RecoveryVerification).Reason != "rollback_pending" {
		t.Fatalf("retained original attempt should remain readable after expiry: %v", err)
	}
	m.opts.accountID = "different-account"
	if err := read.check(t.Context()); err == nil {
		t.Fatal("verification survived an account change")
	}
}

func TestIncidentRollbackLatencyReviewVisibility(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	for _, tc := range []struct {
		sets            []string
		status          string
		namedWritesOnly bool
	}{
		{[]string{ToolsetDiagnose}, "select_core", false},
		{[]string{ToolsetCore, ToolsetDiagnose}, "available", false},
		{[]string{ToolsetCore, ToolsetDiagnose}, "available", true},
	} {
		opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: tc.sets}
		if tc.namedWritesOnly {
			opts.AllowWrites, opts.Environments = true, &EnvironmentConsent{DefaultWrite: false}
		}
		_, m, err := newManagementServer(api.NewClient(backend.URL, testToken), opts)
		if err != nil {
			t.Fatal(err)
		}
		baseline := &recoveryBaseline{App: "alpha", AppID: "app-one", Scope: "default", Latency: &recoveryLatencyBaseline{
			Before: api.DebugRouteLatencyWindow{DeploymentID: "previous"}, Regressed: api.DebugRouteLatencyWindow{DeploymentID: "slow"},
		}}
		review := m.incidentRollbackReview(t.Context(), baseline)
		if review == nil || review.Status != tc.status || review.ApplyAfterApproval != "" ||
			review.PinnedArguments["expected_current_deployment_id"] != "slow" || review.PinnedArguments["target_deployment_id"] != "" {
			t.Fatalf("unexpected read-only review: %+v", review)
		}
		baseline.Scope = "staging"
		if m.incidentRollbackReview(t.Context(), baseline) != nil || m.incidentRollbackReview(t.Context(), nil) != nil {
			t.Fatal("review offered for a named environment or missing evidence")
		}
	}
}
