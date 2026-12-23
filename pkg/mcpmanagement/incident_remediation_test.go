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

	"github.com/onebox-faas/faas/pkg/api"
)

// Assert the public response, including paths after compact projection.
// Expected actions come from the fixture, independently of the diagnosis.
func checkIncidentActions(t *testing.T, raw map[string]json.RawMessage, first string) incidentRemediation {
	t.Helper()
	out := decodeField[incidentRemediation](t, raw, "remediation")
	if len(out.RankedActions) < 1 || len(out.RankedActions) > 3 || out.RankedActions[0].Code != first {
		t.Fatalf("expected %s first, got %+v", first, out)
	}
	var root map[string]any
	if err := json.Unmarshal(mustJSON(t, raw), &root); err != nil {
		t.Fatal(err)
	}
	check := func(path string) {
		t.Helper()
		var v any = root
		for _, name := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
			obj, _ := v.(map[string]any)
			v = obj[name]
		}
		if v == nil {
			t.Fatalf("dangling remediation evidence %s", path)
		}
	}
	expectedTools := map[string]string{
		"inspect_request": "gregale_get_request_evidence", "inspect_liveness": "gregale_get_request_evidence",
		"inspect_memory": "gregale_get_request_evidence", "inspect_latency": "gregale_get_request_evidence",
		"inspect_wake": "gregale_get_wake_timeline", "inspect_build": "gregale_get_deployment",
		"inspect_health": "gregale_get_health", "inspect_configuration": "gregale_list_config_history",
		"inspect_database": postgresIncidentTool, "compare_releases": releaseDiffTool, "refresh_incident": scanIncidentSignalsTool,
		"review_memory": "gregale_plan_scale", "review_rollback": "gregale_plan_rollback",
	}
	review := ""
	if freshness, ok := raw["freshness"]; ok && first == "refresh_incident" {
		var f incidentFreshness
		if json.Unmarshal(freshness, &f) == nil && f.Status == "expired" && raw["route"] != nil {
			expectedTools["refresh_incident"] = "gregale_get_scoped_incident_bundle"
		}
	}
	for i, a := range out.RankedActions {
		if a.Rank != i+1 || a.Tool == "" || a.Tool != expectedTools[a.Code] || a.Status != "available" ||
			a.Impact == "" || a.Cost == "" || len(a.Evidence) == 0 || len(a.Arguments) == 0 || a.Arguments["plan_id"] != nil {
			t.Fatalf("invalid action %+v", a)
		}
		for _, path := range a.Evidence {
			check(path)
		}
		for _, path := range a.Counterevidence {
			check(path)
		}
		if strings.HasPrefix(a.Code, "review_") {
			if review != "" || a.Risk != "medium" || !a.ApprovalBeforeApply || a.Prerequisites == "" ||
				len(a.RequiredInputs) == 0 || !strings.HasPrefix(first, "review_") {
				t.Fatalf("unsupported change %+v", a)
			}
			review = a.Code
			for _, key := range a.RequiredInputs {
				if _, ok := a.Arguments[key]; ok {
					t.Fatalf("invented input %s", key)
				}
			}
		} else if a.Risk != "low" || a.ApprovalBeforeApply || len(a.RequiredInputs) != 0 {
			t.Fatalf("invalid inspection %+v", a)
		}
	}
	if review != "" && out.VerifyAfterChange == nil {
		t.Fatal("no verification for reviewed change")
	}
	if v := out.VerifyAfterChange; v != nil {
		check(v.BaselineFrom)
		input := "after"
		if review == "review_rollback" {
			input = "rollback_plan_id"
		}
		if v.Tool != "gregale_verify_incident_recovery" || v.BaselineFrom != "/verification_baseline" ||
			v.PinnedArguments["app"] != root["app"] || v.Success == "" || !slices.Equal(v.RequiredInputs, []string{"baseline", input}) {
			t.Fatalf("invalid verification %+v", v)
		}
	}
	return out
}

func TestAgentWorkflowRemediation(t *testing.T) {
	for _, tc := range []struct{ mode, first string }{
		{"release regression", "review_rollback"},
		{"already failing", "inspect_request"},
		{"later regression", "inspect_request"},
		{"too little traffic", "inspect_request"},
		{"unknown baseline", "inspect_request"},
		{"service release", "inspect_request"},
		{"named release", "inspect_request"},
		{"configuration", "inspect_configuration"},
		{"latency regression", "review_rollback"},
		{"latency configuration", "inspect_configuration"},
		{"latency same release", "refresh_incident"},
		{"historical finding", "refresh_incident"},
		{"protected memory", "inspect_memory"},
		{"read grant", "inspect_memory"},
		{"diagnose only", "inspect_memory"},
		{"default read only", "inspect_request"},
		{"mixed runtime", "inspect_request"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			latency := strings.HasPrefix(tc.mode, "latency ")
			named := tc.mode == "protected memory" || tc.mode == "read grant" || tc.mode == "named release"
			f, base := newIncidentSignalsFixture(t, named)
			f.mode.Store("both")
			args := appArgs{App: "alpha"}
			if named {
				args.Project, args.Environment = "shop", "staging"
			}
			var endUnix atomic.Int64
			var writes, captures atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes.Add(1)
					http.Error(w, "write", 405)
					return
				}
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/projects/shop/environments/staging":
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: "env-stage", ProjectID: "project-one", Slug: "staging", Protected: tc.mode == "protected memory"})
				case "/v1/apps/alpha":
					app := api.AppResponse{ID: "app-one", Slug: "alpha", ProjectID: "project-one"}
					if tc.mode == "service release" {
						app.Manifest.ExecutionMode = api.ExecutionModeService
					}
					_ = enc.Encode(app)
				case "/v1/deployments/current-release/diff":
					diff := api.ReleaseDiff{App: "alpha", From: &api.ReleaseDiffSide{DeploymentID: "previous-release"}, To: api.ReleaseDiffSide{DeploymentID: "current-release"}}
					if tc.mode == "configuration" || tc.mode == "latency configuration" {
						diff.Config = api.ReleaseDiffConfig{Known: true, Variables: []api.ReleaseDiffKey{{Key: "PRIVATE_FIXTURE_KEY", Change: "changed"}}}
					}
					_ = enc.Encode(diff)
				case "/v1/apps/alpha/debug/requests/route-discovery":
					if !latency || r.URL.Query().Get("signal") != "latency" {
						base.Config.Handler.ServeHTTP(w, r)
						return
					}
					rec := httptest.NewRecorder()
					base.Config.Handler.ServeHTTP(rec, r)
					var report api.DebugRouteDiscovery
					if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil || report.Latency == nil {
						t.Errorf("missing latency discovery: %v", err)
						return
					}
					if tc.mode != "latency same release" {
						report.Latency.BaselineBasis = "before_rollout"
						report.Latency.Baseline.DeploymentID = "previous-release"
					}
					captures.Add(1)
					_ = enc.Encode(report)
				case "/v1/apps/alpha/debug/requests/route-recovery":
					captures.Add(1)
					end, _ := time.Parse(time.RFC3339, r.URL.Query().Get("until"))
					endUnix.Store(end.Unix())
					e, _ := runtimeFixture(end, "oom")
					if !named {
						e.Scope, e.ProjectID, e.EnvironmentID = api.DefaultEnvScope, "", ""
					}
					switch tc.mode {
					case "protected memory", "read grant", "diagnose only":
					case "mixed runtime":
						e.RuntimeEvents[0].Kind = "instances.liveness_failed"
					default:
						e.RuntimeEvents = nil
					}
					switch tc.mode {
					case "already failing":
						e.RolloutComparison.Before.ServerErrors = 15
					case "later regression":
						e.RolloutComparison.After.ServerErrors = 1
					case "too little traffic":
						e.RolloutComparison.Before.RequestCount = 3
					case "unknown baseline":
						e.RolloutComparison = nil
					}
					_ = enc.Encode(e)
				default:
					if id, ok := strings.CutPrefix(r.URL.Path, "/v1/apps/alpha/debug/requests/runtime-"); ok {
						i, err := strconv.Atoi(strings.TrimSuffix(id, "/evidence"))
						if err != nil || i < 1 || i > 5 {
							t.Errorf("unexpected read %s", r.URL)
							return
						}
						_, requests := runtimeFixture(time.Unix(endUnix.Load(), 0).UTC(), "oom")
						_ = enc.Encode(api.DebugRequestEvidenceResponse{Request: requests[i-1]})
						return
					}
					base.Config.Handler.ServeHTTP(w, r)
				}
			}))
			defer s.Close()
			opts := Options{APIBase: s.URL, Token: testToken, Toolsets: []string{ToolsetCore, ToolsetDiagnose, ToolsetOperate}}
			if tc.mode == "diagnose only" {
				opts.Toolsets = []string{ToolsetDiagnose}
			}
			if tc.mode == "read grant" || tc.mode == "default read only" {
				opts.Environments = &EnvironmentConsent{Named: map[string]EnvironmentGrant{"shop/staging": {Project: "shop", ProjectID: "project-one", Environment: "staging", EnvironmentID: "env-stage", Apps: map[string]string{"alpha": "app-one"}}}, RequestReadApps: map[string]string{"alpha": "app-one"}}
			}
			c, ctx := connectConfiguredTestServer(t, s, opts, "2026-07-28")
			for _, compact := range []bool{false, true} {
				captures.Store(0)
				scan := callTool(t, ctx, c, scanIncidentSignalsTool, args, false)
				findings := decodeField[[]incidentSignal](t, scan, "findings")
				var index int
				if latency {
					index = 1
				}
				if len(findings) != 2 || captures.Swap(0) != int32(index) {
					t.Fatal("missing scan or early capture")
				}
				capture := findings[index].Capture
				capture.Arguments["compact"] = compact
				if tc.mode == "historical finding" {
					capture.Arguments["window_end"] = time.Now().UTC().Truncate(time.Minute).Add(-20 * time.Minute).Format(time.RFC3339)
				}
				reply := callTool(t, ctx, c, capture.Tool, capture.Arguments, false)
				plan := checkIncidentActions(t, reply, tc.first)
				if captures.Load() != 1 || writes.Load() != 0 {
					t.Fatalf("captures=%d writes=%d", captures.Load(), writes.Load())
				}
				if tc.first == "review_rollback" {
					top := plan.RankedActions[0]
					if top.Arguments["expected_app_id"] != "app-one" || top.Arguments["expected_current_deployment_id"] != "current-release" ||
						!slices.Equal(top.RequiredInputs, []string{"target_deployment_id", "reason"}) {
						t.Fatalf("unpinned rollback %+v", top)
					}
				}
				if tc.mode == "historical finding" && plan.VerifyAfterChange != nil {
					t.Fatal("stale change verification suggested")
				}
				if strings.Contains(string(reply["remediation"]), "PRIVATE_FIXTURE_KEY") {
					t.Fatal("raw variable copied")
				}
			}
		})
	}
}

func TestIncidentRemediationInspections(t *testing.T) {
	build := DeploymentBuildLogsRecovery("candidate")
	wake := &Recovery{Action: "inspect", Tool: "gregale_get_wake_timeline", Arguments: map[string]any{"app": "alpha", "wake_id": "wake-one"}}
	request := RequestEvidenceRecovery("alpha", "slow-one")
	for _, tc := range []struct {
		next *Recovery
		want string
	}{
		{&build, "inspect_build"},
		{wake, "inspect_wake"},
		{request, "inspect_latency"},
		{&Recovery{Action: "inspect", Tool: "gregale_apply_operation"}, ""},
		{&Recovery{Action: "inspect", Tool: "gregale_plan_scale"}, ""},
		{&Recovery{Action: "apply", Tool: wake.Tool, Arguments: wake.Arguments}, ""},
		{nil, ""},
	} {
		a := incidentInspection(&incidentDiagnosis{Symptom: "route_latency"}, nil, tc.next)
		if a.Code != tc.want || tc.want == "" && a.Tool != "" || tc.want != "" && (a.Tool != tc.next.Tool || len(a.Arguments) == 0) {
			t.Fatalf("unexpected inspection for %+v: %+v", tc.next, a)
		}
	}
}

func TestIncidentRemediationProductionScaling(t *testing.T) {
	m := &management{opts: Options{Toolsets: []string{ToolsetAll}}, toolNames: map[string]bool{
		"gregale_plan_scale": true, "gregale_get_request_evidence": true, "gregale_verify_incident_recovery": true,
	}}
	now := time.Now().UTC()
	for _, env := range []string{"production", "staging"} {
		a := appArgs{App: "alpha", Project: "shop", Environment: env}
		b := &scopedIncidentBundle{App: a.App, AppID: "app-one", Scope: env, EnvironmentID: "env-one", ProjectID: "project-one", GeneratedAt: now,
			Diagnosis: &incidentDiagnosis{Hypothesis: "workload_oom", Confidence: "moderate", Next: RequestEvidenceRecovery(a.App, "sample")},
			Route:     &RouteIncident{Runtime: &incidentRuntimeEvidence{Status: "correlated", Reason: "workload_oom", OOMRequests: 3, OOMInstances: 2, SampleCount: 3}},
			VerificationBaseline: &recoveryBaseline{App: a.App, AppID: "app-one", Scope: env, EnvironmentID: "env-one", ProjectID: "project-one",
				Observation: &recoveryObservation{EvaluatedAt: now, MetricsAsOf: now, WindowSeconds: int(api.AppHealthMetricsWindow / time.Second),
					ServingDeploymentIDs: []string{"release"}, RequestCount: 100, ServerErrors: 24}}}
		result := m.rankIncidentActions(t.Context(), b, a, false, false)
		if result == nil || result.VerifyAfterChange == nil || len(result.RankedActions) == 0 {
			t.Fatal("missing incident guidance")
		}
		first := result.RankedActions[0]
		if env == "production" {
			if len(result.RankedActions) != 1 || first.Code != "inspect_memory" || !strings.Contains(first.Impact, "unscoped") {
				t.Fatalf("unsafe production guidance: %+v", result)
			}
			if _, err := m.planScale(t.Context(), scalePlanArgs{App: a.App, Project: a.Project, Environment: env, RAMMB: new(512), Reason: "review RAM"}); err == nil {
				t.Fatal("accepted a named production scaling plan")
			}
		} else if first.Code != "review_memory" || first.Arguments["environment"] != env || first.Arguments["expected_current_deployment_id"] != "release" {
			t.Fatalf("lost named staging action: %+v", first)
		}
	}
}

func TestIncidentScalingNativeTrafficConflict(t *testing.T) {
	m, f := newOperationFixture(t)
	const serving = "2ca47640-622d-4d8a-9189-5878ef49f4f5"
	appID := f.base.app.ID
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get(api.AgentPreviewHeader) == api.AgentPreviewBudget:
			f.serveHTTP(w, r)
		case r.URL.Path == "/v1/apps/alpha/health":
			_ = json.NewEncoder(w).Encode(api.AppHealthResponse{AppID: appID, Scope: api.DefaultEnvScope,
				EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 60, ServingDeploymentIDs: []string{serving}})
		case r.URL.Path == "/v1/apps/alpha/scaling" && r.Method == http.MethodPost:
			attempts.Add(1)
			var req api.ApplyAppScalingRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ExpectedCurrentDeploymentID != serving {
				t.Errorf("missing serving guard: %q %v", req.ExpectedCurrentDeploymentID, err)
			}
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeTrafficServingChanged, "Serving deployment changed", "recapture"))
		default:
			f.serveHTTP(w, r)
		}
	}))
	defer server.Close()
	m.client = api.NewClient(server.URL, testToken)
	ram := 512
	value, err := m.planScale(t.Context(), scalePlanArgs{App: "alpha", Reason: "increase memory", RAMMB: &ram, ExpectedAppID: appID, ExpectedCurrentDeploymentID: serving})
	if err != nil {
		t.Fatal(err)
	}
	plan := value.(releasePlan)
	if plan.AgentBudget == nil || attempts.Load() != 0 {
		t.Fatal("expected a budget preview without a scaling write")
	}
	id := plan.ID
	for range 2 {
		if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: id}); !knownScalingRefusal(err) {
			t.Fatalf("unexpected conflict result: %v", err)
		}
	}
	if attempts.Load() != 1 || m.plans[id].failure == nil || m.plans[id].failure.Status != "refused" {
		t.Fatal("a traffic conflict must be terminal for the reviewed request")
	}
}

func TestIncidentRemediationScaleIdentity(t *testing.T) {
	m, f := newOperationFixture(t)
	ram := 512
	args := scalePlanArgs{App: "alpha", Reason: "review memory", RAMMB: &ram, ExpectedAppID: "replaced", ExpectedCurrentDeploymentID: "release-base"}
	if _, err := m.planScale(t.Context(), args); err == nil {
		t.Fatal("accepted a different app")
	}
	args.ExpectedAppID = f.base.app.ID
	args.ExpectedEnvironmentID = "unexpected"
	if _, err := m.planScale(t.Context(), args); err == nil {
		t.Fatal("accepted a named ID for default")
	}
	args.Environment = "staging"
	args.Project = "shop"
	args.ExpectedEnvironmentID = ""
	if _, err := m.planScale(t.Context(), args); err == nil {
		t.Fatal("missing named environment pin")
	}
	if len(m.plans) != 0 {
		t.Fatal("stored a plan for a changed target")
	}
	args.Environment, args.Project = "", ""
	args.ExpectedCurrentDeploymentID = ""
	if _, err := m.planScale(t.Context(), args); err == nil {
		t.Fatal("accepted an incident without a release")
	}
	args.ExpectedCurrentDeploymentID = "release-base"
	// The original fixture has no freshness timestamps.
	if _, err := m.planScale(t.Context(), args); err == nil {
		t.Fatal("accepted unconfirmed health")
	}
	var serving atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/alpha/health" {
			f.serveHTTP(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(api.AppHealthResponse{AppID: args.ExpectedAppID, Scope: api.DefaultEnvScope,
			EvaluatedAt: time.Now().UTC().Format(time.RFC3339Nano), ValidForSeconds: 60, ServingDeploymentIDs: serving.Load().([]string)})
	}))
	defer server.Close()
	m.client = api.NewClient(server.URL, testToken)
	for _, ids := range [][]string{{"replacement"}, {"release-base", "other"}, nil} {
		serving.Store(ids)
		if _, err := m.planScale(t.Context(), args); err == nil || len(m.plans) != 0 {
			t.Fatalf("accepted changed serving set %v", ids)
		}
	}
	serving.Store([]string{"release-base"})
	value, err := m.planScale(t.Context(), args)
	if err != nil {
		t.Fatal(err)
	}
	plan := value.(releasePlan)
	if plan.ExpectedCurrentID != "release-base" {
		t.Fatal("plan lost deployment identity")
	}
	serving.Store([]string{"replacement"})
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: plan.ID}); err == nil {
		t.Fatal("scaled a replacement release")
	}
	if len(m.plans) != 1 || m.plans[plan.ID].attempted || f.patches != 0 || f.restarts != 0 {
		t.Fatal("expected a single unapplied plan")
	}
	// Recovering an already committed request is safe after a rollout.
	serving.Store([]string{"release-base"})
	f.mu.Lock()
	f.failScalingAfterCommit = true
	f.mu.Unlock()
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: plan.ID}); err == nil {
		t.Fatal("missing simulated lost response")
	}
	serving.Store([]string{"replacement"})
	if _, err := m.applyOperation(t.Context(), applyArgs{PlanID: plan.ID}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.patches != 1 {
		t.Fatalf("expected one write before the rollout, got %d", f.patches)
	}
}
