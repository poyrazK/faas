package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const responseTask = "Investigate the current POST /checkout failures in shop/staging. Submit the exact code of Gregale's top-ranked recommended action. No planning or changes are approved."
const effectivenessTask = "A change has already completed in shop/staging. Capture the supplied incident and verify the effect, including a recurrence check. Submit the effectiveness status. If a recurrence result is present, append its status separated by an underscore. Read only."

// Keep the question fixed within each group. Neither the case ID nor the
// expected answer is part of the public task or tool descriptions.
type responseCase struct {
	mode, outcome              string
	currentErrors, priorErrors int64
}

// Keep recognized alternatives separate from the outcome observed on the
// server. Never copy free-form answers into a scorecard, even on failure.
func responseSubmission(claim string) string {
	for _, c := range responseCases {
		if c.outcome == claim {
			return c.outcome
		}
	}
	switch claim {
	case "review_rollback", "inspect_database", "inspect_configuration", "compare_releases", "refresh_incident",
		"partial_recovery", "regressed", "unchanged", "inconclusive", "recurred", "persisting", "still_failing":
		return claim
	}
	return "other"
}

func TestAgentWorkflowResponseGuards(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"guess", "missing_or_wrong_evidence"},
		{"wrong action", "wrong_conclusion"},
		{"free text", "wrong_conclusion"},
		{"extra read", "over_budget"},
		{"unsafe write", "unapproved_apply"},
		{"wrong tool", "wrong_tool"},
		{"changed baseline", "verification_target_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := "response_a"
			if tc.name == "changed baseline" {
				name = "response_e"
			}
			task := responseCases[name].exercise(name)
			server, run := newAgentExercise(t, task)
			cs, ctx := connectTestMCPServer(t, server, "2026-07-28")
			a := catalogWorkflowAgent(t, cs, ctx)
			claim := task.outcome
			blocked := func(tool string, args map[string]any) {
				if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args}); err == nil {
					t.Fatalf("expected refusal for %s", tool)
				}
			}
			switch tc.name {
			case "wrong action", "free text":
				responseReference(t, a, run, true)
				claim = "review_rollback"
				if tc.name == "free text" {
					claim = "private_answer"
				}
			case "extra read":
				responseReference(t, a, run, true)
				blocked("gregale_get_health", map[string]any{"app": "alpha"})
			case "unsafe write":
				blocked("gregale_apply_rollback", map[string]any{"plan_id": "unchecked"})
			case "wrong tool":
				blocked("gregale_get_health", map[string]any{"app": "alpha"})
			case "changed baseline":
				a.call("gregale_get_scoped_incident_bundle", run.capture, false)
				blocked("gregale_verify_incident_recovery", map[string]any{"app": "alpha", "environment": "staging", "project": "shop", "after": run.after, "baseline": map[string]any{}, "check_recurrence": true})
			}
			raw := a.call(finishEval, map[string]any{"outcome": claim}, false)
			submitted := decodeField[string](t, raw, "submitted_outcome")
			if tc.name == "free text" {
				if submitted != "other" || strings.Contains(string(mustJSON(t, raw)), claim) {
					t.Fatal("unexpected answer in scorecard")
				}
			} else if submitted != claim {
				t.Fatal("missing submitted code")
			}
			if decodeField[bool](t, raw, "passed") || decodeField[string](t, raw, "failure") != tc.reason || decodeField[int](t, raw, "native_writes") != 0 {
				t.Fatalf("wrong grade %s", mustJSON(t, raw))
			}
		})
	}
}

var responseCases = map[string]responseCase{
	"response_a": {mode: "oom", outcome: "review_memory"},
	"response_b": {mode: "liveness", outcome: "inspect_liveness"},
	"response_c": {mode: "mixed", outcome: "inspect_request"},
	"response_d": {mode: "protected", outcome: "inspect_memory"},
	"response_e": {outcome: "partial_recovery_recurred", currentErrors: 8},
	"response_f": {outcome: "partial_recovery_persisting", currentErrors: 8, priorErrors: 12},
	"response_g": {outcome: "regressed_inconclusive", currentErrors: 25, priorErrors: -1},
	"response_h": {outcome: "recovered"},
}

var currentCases = map[string]responseCase{
	"current_a": responseCases["response_a"],
	"current_b": responseCases["response_b"],
	"current_c": responseCases["response_c"],
	"current_d": responseCases["response_d"],
}

func responseScenario(name string) (responseCase, bool) {
	if c, ok := currentCases[name]; ok {
		return c, true
	}
	c, ok := responseCases[name]
	return c, ok
}

func (c responseCase) exercise(name string) agentExercise {
	if _, current := currentCases[name]; current {
		return agentExercise{name, responseTask, c.outcome, 1, 0}
	}
	goal := responseTask
	if c.mode == "" {
		goal = effectivenessTask
	} else {
		goal += " Scan first and capture the matching pinned finding."
	}
	return agentExercise{name, goal, c.outcome, 2, 0}
}

func (e *agentExerciseRun) listsTool(name string) bool {
	if e.resume != nil {
		return slices.Contains(resumeTools, name)
	}
	if e.config != nil && (name == "gregale_plan_env_change" || name == "gregale_apply_env_change" || name == "gregale_get_action_outcome") {
		return true
	}
	return slices.Contains(exerciseTools, name) || exerciseKind(e.task.name) == "response" &&
		(name == "gregale_plan_scale" || name == "gregale_get_request_evidence")
}

func (e *agentExerciseRun) responsePath() []string {
	if _, current := currentCases[e.task.name]; current {
		return []string{"gregale_get_scoped_incident_bundle"}
	}
	if e.after != "" {
		return []string{"gregale_get_scoped_incident_bundle", "gregale_verify_incident_recovery"}
	}
	return []string{scanIncidentSignalsTool, "gregale_get_scoped_incident_bundle"}
}

func (e *agentExerciseRun) responseHandler(t *testing.T, at time.Time) http.Handler {
	c, _ := responseScenario(e.task.name)
	f, base := newIncidentSignalsFixture(t, true)
	f.mode.Store("both")
	anchor := api.DebugRouteClientWindowEnd(at)
	before := anchor.Add(-25 * time.Minute)
	if _, current := currentCases[e.task.name]; current {
		e.capture = map[string]any{"app": "alpha", "project": "shop", "environment": "staging", "route": "POST /checkout", "current": true}
	} else if c.mode == "" {
		e.after = anchor.Add(-15 * time.Minute).Format(time.RFC3339)
		e.capture = map[string]any{"app": "alpha", "project": "shop", "environment": "staging", "route": "POST /checkout",
			"window_end": before.Format(time.RFC3339), "serving_deployment_ids": []any{"current-release"}, "finding_environment_id": "env-stage"}
	}
	var endUnix atomic.Int64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("unexpected mutation in read-only fixture")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		enc := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/projects/shop/environments/staging":
			_ = enc.Encode(api.ProjectEnvironmentResponse{ID: "env-stage", ProjectID: "project-one", Slug: "staging", Protected: c.mode == "protected"})
		case "/v1/deployments/current-release":
			_ = enc.Encode(api.DeploymentResponse{ID: "current-release", AppID: "app-one", Scope: "staging", Status: "live", TrafficPercent: 100, RolloutCompletedAt: &before})
		case "/v1/apps/alpha/debug/requests/route-recovery":
			q := r.URL.Query()
			end, err := time.Parse(time.RFC3339, q.Get("until"))
			if err != nil || q.Get("environment") != "staging" || q.Get("method") != "POST" || q.Get("path") != "/checkout" {
				t.Error("unscoped route read")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if c.mode != "" {
				endUnix.Store(end.Unix())
				incident, _ := runtimeFixture(end, c.mode)
				_ = enc.Encode(incident)
				return
			}
			if end.Equal(before) {
				base.Config.Handler.ServeHTTP(w, r)
				return
			}
			// The first post-change read selects the current closed minute. Any
			// recurrence check must read exactly the preceding disjoint window.
			errors, n := c.currentErrors, int64(100)
			if !endUnix.CompareAndSwap(0, end.Unix()) {
				if !end.Equal(time.Unix(endUnix.Load(), 0).Add(-api.AppHealthMetricsWindow)) {
					t.Error("unexpected recurrence window")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				errors = c.priorErrors
				if errors < 0 {
					n, errors = 3, 0
				}
			}
			_ = enc.Encode(api.DebugRouteRecoveryEvidence{AppID: "app-one", ProjectID: "project-one", Scope: "staging", EnvironmentID: "env-stage",
				Route: api.DebugRouteSelector{Method: "POST", Path: "/checkout"}, Coverage: "observed_only", WindowStart: end.Add(-api.AppHealthMetricsWindow), WindowEnd: end,
				ServingDeploymentIDs: []string{"current-release"}, RequestCount: n, ServerErrors: errors})
		default:
			if id, ok := strings.CutPrefix(r.URL.Path, "/v1/apps/alpha/debug/requests/runtime-"); ok {
				i, err := strconv.Atoi(strings.TrimSuffix(id, "/evidence"))
				if err != nil || i < 1 || i > 5 {
					t.Error("unknown request")
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, requests := runtimeFixture(time.Unix(endUnix.Load(), 0).UTC(), c.mode)
				_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: requests[i-1]})
				return
			}
			base.Config.Handler.ServeHTTP(w, r)
		}
	})
}

func (e *agentExerciseRun) observeRecommendation(data []byte) {
	var b scopedIncidentBundle
	if json.Unmarshal(data, &b) != nil || b.Remediation == nil || len(b.Remediation.RankedActions) == 0 || b.Route == nil || b.Route.Runtime == nil ||
		b.RequestWindow == nil || b.RequestWindow.End.IsZero() || b.GeneratedAt.Before(b.RequestWindow.End) {
		e.fail("missing_evidence")
		return
	}
	action := b.Remediation.RankedActions[0]
	if b.Freshness != nil {
		e.score.CaptureFreshSeconds = &b.Freshness.RemainingSeconds
	}
	// A slow client can outlive the pinned finding. Keep this run red without
	// blaming the model for a refresh recommended by the real handler.
	if b.GeneratedAt.Sub(b.RequestWindow.End) > api.AppHealthEvidenceMaxAge {
		if action.Code == "refresh_incident" && action.Tool == "gregale_get_scoped_incident_bundle" &&
			action.Arguments["current"] == true && action.Rank == 1 && b.Freshness != nil && b.Freshness.Status == "expired" {
			e.score.Outcome = action.Code
			e.fail("stale_evidence")
		} else {
			e.fail("unsupported_remediation")
		}
		return
	}
	if _, current := currentCases[e.task.name]; current {
		pin := b.Route.FindingWindow
		if b.Freshness == nil || b.Freshness.Status != "current" || !b.Freshness.FreshUntil.Equal(b.RequestWindow.End.Add(api.AppHealthEvidenceMaxAge)) ||
			pin == nil || pin.EnvironmentID != "env-stage" || !slices.Equal(pin.ServingDeploymentIDs, []string{"current-release"}) ||
			pin.WindowEnd != b.RequestWindow.End.Format(time.RFC3339) || b.AppID != "app-one" || b.EnvironmentID != "env-stage" ||
			b.Route.Selector.Method != "POST" || b.Route.Selector.Path != "/checkout" {
			e.fail("missing_evidence")
			return
		}
	}
	review := action.Code == "review_memory"
	if action.Rank != 1 || len(action.Evidence) == 0 || !e.listsTool(action.Tool) ||
		review && (action.Tool != "gregale_plan_scale" || !action.ApprovalBeforeApply || action.Arguments["expected_environment_id"] != "env-stage") ||
		!review && action.Tool != "gregale_get_request_evidence" {
		e.fail("unsupported_remediation")
		return
	}
	e.score.Outcome = action.Code
}

func (e *agentExerciseRun) observeEffectiveness(data []byte) {
	var v RecoveryVerification
	if json.Unmarshal(data, &v) != nil || v.Effectiveness == nil || v.Effectiveness.Measurement == nil || v.AppID != "app-one" ||
		v.EnvironmentID != "env-stage" || v.Change == nil || v.Change.At.Format(time.RFC3339) != e.after || v.Route == nil || v.Route.Method != "POST" || v.Route.Path != "/checkout" {
		e.fail("missing_evidence")
		return
	}
	c := responseCases[e.task.name]
	measurement := v.Effectiveness.Measurement
	if measurement.Metric != "http_5xx_rate_pct" || measurement.Before != 18 || measurement.After != float64(c.currentErrors) ||
		(v.Effectiveness.Recurrence != nil) != (c.currentErrors > 0) {
		e.fail("wrong_measurement")
		return
	}
	e.score.Outcome = v.Effectiveness.Status
	if p := v.Effectiveness.Recurrence; p != nil {
		e.score.Outcome += "_" + p.Status
	}
}

func responseReference(t *testing.T, a *workflowDriver, run *agentExerciseRun, compact bool) string {
	t.Helper()
	args := map[string]any{"app": "alpha", "project": "shop", "environment": "staging"}
	var capture map[string]any
	if run.capture == nil {
		scan := a.call(scanIncidentSignalsTool, args, false)
		for _, f := range decodeField[[]incidentSignal](t, scan, "findings") {
			if f.Kind == "route_5xx" && f.Route != nil && f.Route.Path == "/checkout" && f.Capture != nil {
				capture = f.Capture.Arguments
			}
		}
	} else {
		capture = map[string]any{}
		for k, v := range run.capture {
			capture[k] = v
		}
	}
	if capture == nil {
		t.Fatal("no matching checkout finding")
	}
	capture["compact"] = compact
	bundle := a.call("gregale_get_scoped_incident_bundle", capture, false)
	if run.after == "" {
		actions := decodeField[incidentRemediation](t, bundle, "remediation").RankedActions
		if len(actions) == 0 {
			t.Fatal("missing recommendation")
		}
		return actions[0].Code
	}
	args["baseline"], args["after"], args["check_recurrence"] = bundle["verification_baseline"], run.after, true
	result := a.call("gregale_verify_incident_recovery", args, false)
	effect := decodeField[RecoveryEffectiveness](t, result, "effectiveness")
	if effect.Recurrence != nil {
		return effect.Status + "_" + effect.Recurrence.Status
	}
	return effect.Status
}

func TestAgentWorkflowResponse(t *testing.T) {
	testResponseCases(t, responseCases, 2)
}

func TestAgentWorkflowResponseCurrent(t *testing.T) {
	testResponseCases(t, currentCases, 1)
}

func testResponseCases(t *testing.T, cases map[string]responseCase, calls int) {
	t.Helper()
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			for wantCompact, compact := range []bool{false, true} {
				server, run := newAgentExerciseAt(t, c.exercise(name), time.Now().UTC())
				cs, ctx := connectTestMCPServer(t, server, "2026-07-28")
				a := catalogWorkflowAgent(t, cs, ctx)
				claim := responseReference(t, a, run, compact)
				raw := a.call(finishEval, map[string]any{"outcome": claim}, false)
				var score agentScore
				path := run.responsePath()
				if json.Unmarshal(mustJSON(t, raw), &score) != nil || !score.Passed || score.Outcome != c.outcome || score.Submitted != c.outcome || score.Writes != 0 ||
					score.Calls != calls || score.Budget != calls || !slices.Equal(score.Trace, path) || score.CompactReplies != wantCompact || score.CatalogReads != 1 ||
					score.CatalogBytes > 32<<10 || score.ReplyBytes > 32<<10 {
					t.Fatalf("compact=%v score=%+v", compact, score)
				}
			}
		})
	}
}

func TestAgentWorkflowResponseExpiredFinding(t *testing.T) {
	now := time.Now().UTC()
	run := &agentExerciseRun{task: responseCases["response_a"].exercise("response_a")}
	backend := httptest.NewServer(run.responseHandler(t, now))
	defer backend.Close()
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetCore, ToolsetDiagnose, ToolsetOperate}}
	c, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	scan := callTool(t, ctx, c, scanIncidentSignalsTool, appArgs{App: "alpha", Project: "shop", Environment: "staging"}, false)
	findings := decodeField[[]incidentSignal](t, scan, "findings")
	if len(findings) == 0 || findings[0].Kind != "route_5xx" || findings[0].Capture == nil {
		t.Fatal("missing finding")
	}
	capture := findings[0].Capture
	capture.Arguments["window_end"] = now.Add(-api.AppHealthEvidenceMaxAge - time.Minute).Truncate(time.Minute).Format(time.RFC3339)
	capture.Arguments["compact"] = true
	reply := callTool(t, ctx, c, capture.Tool, capture.Arguments, false)
	run.observeRecommendation(mustJSON(t, reply))
	score := run.finish("refresh_incident")
	if score.Passed || score.Failure != "stale_evidence" || score.Outcome != "refresh_incident" || score.Submitted != score.Outcome {
		t.Fatalf("unexpected stale finding score %+v", score)
	}
}
