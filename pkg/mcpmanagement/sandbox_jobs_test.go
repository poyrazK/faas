package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobDefinitionHistoryMCP(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/sandbox-job-definitions/ci/history?before_revision=8&limit=1" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		_, _ = w.Write([]byte(`{"name":"ci","items":[{"revision":7,"method":"promotion","gate":{"outcome":"passed","matching":{"pairs":[{"current_job_id":"new","baseline_job_id":"old"}]}}}],"next_before_revision":7}`))
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, Toolsets: []string{ToolsetSandbox}}, api.MCPProtocolVersion)
	res := callTool(t, ctx, cs, "gregale_get_sandbox_job_definition_history", map[string]any{"name": "ci", "limit": 1, "before_revision": 8}, false)
	if string(res["next_before_revision"]) != "7" || !strings.Contains(string(res["items"]), `"baseline_job_id":"old"`) {
		t.Fatalf("history %v", res)
	}
}

func TestSandboxJobDefinitionProtectionMCP(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "PUT /v1/sandbox-job-definitions/ci/protection":
			var p api.SandboxJobDefinitionProtection
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil || !p.RequireDraft || !p.RequirePassingGate || p.MaxRuntimeGrowthPercent == nil || *p.MaxRuntimeGrowthPercent != 0 {
				t.Errorf("policy %+v %v", p, err)
			}
			_ = json.NewEncoder(w).Encode(p)
		case "GET /v1/sandbox-job-definitions/ci/protection":
			_, _ = w.Write([]byte(`{"require_draft":true,"require_passing_gate":true,"max_runtime_growth_percent":0}`))
		case "DELETE /v1/sandbox-job-definitions/ci/protection":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, SandboxWrites: true, Toolsets: []string{ToolsetSandbox}}, api.MCPProtocolVersion)
	name := map[string]any{"name": "ci"}
	saved := callTool(t, ctx, cs, "gregale_put_sandbox_job_definition_protection", map[string]any{"name": "ci", "require_draft": true, "require_passing_gate": true, "max_runtime_growth_percent": 0}, false)
	got := callTool(t, ctx, cs, "gregale_get_sandbox_job_definition_protection", name, false)
	if string(saved["require_passing_gate"]) != "true" || string(got["max_runtime_growth_percent"]) != "0" {
		t.Fatalf("saved %v get %v", saved, got)
	}
	deleted := callTool(t, ctx, cs, "gregale_delete_sandbox_job_definition_protection", name, false)
	if string(deleted["deleted"]) != "true" {
		t.Fatalf("delete %v", deleted)
	}
}

func TestSandboxJobPullRequestTriggerMCP(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "PUT /v1/sandbox-job-definitions/ci/pull-request-trigger":
			var trigger api.SandboxJobPullRequestTrigger
			if err := json.NewDecoder(r.Body).Decode(&trigger); err != nil || trigger.Repository != "acme/api" || len(trigger.BaseBranches) != 1 || trigger.BaseBranches[0] != "main" {
				t.Errorf("trigger %+v %v", trigger, err)
			}
			_ = json.NewEncoder(w).Encode(trigger)
		case "GET /v1/sandbox-job-definitions/ci/pull-request-trigger":
			_, _ = w.Write([]byte(`{"repository":"acme/api","installation_id":7}`))
		case "DELETE /v1/sandbox-job-definitions/ci/pull-request-trigger":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
		}
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, SandboxWrites: true, Toolsets: []string{ToolsetSandbox}}, api.MCPProtocolVersion)
	name := map[string]any{"name": "ci"}
	saved := callTool(t, ctx, cs, "gregale_put_sandbox_job_pull_request_trigger", map[string]any{"name": "ci", "repository": "acme/api", "base_branches": []string{"main"}}, false)
	got := callTool(t, ctx, cs, "gregale_get_sandbox_job_pull_request_trigger", name, false)
	if string(saved["base_branches"]) != `["main"]` || string(got["installation_id"]) != "7" {
		t.Fatalf("saved %v get %v", saved, got)
	}
	if deleted := callTool(t, ctx, cs, "gregale_delete_sandbox_job_pull_request_trigger", name, false); string(deleted["deleted"]) != "true" {
		t.Fatalf("delete %v", deleted)
	}
}

func TestSandboxJobDefinitionPromotionPreviewMCP(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/sandbox-job-definitions/ci/preview-promotion" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		var req api.SandboxJobDefinitionPromotion
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Revision != 7 || req.ExpectedActiveRevision != 6 || !req.RequirePassingGate || req.MaxRuntimeGrowthPercent != nil {
			t.Errorf("preview %+v %v", req, err)
		}
		_, _ = w.Write([]byte(`{"ready":false,"protected":true,"gate":"not_evaluated","blockers":["insufficient_evidence"],"comparable_pairs":3,"required_runs":5}`))
	}))
	defer control.Close()
	// The MCP client can inspect readiness with writes disabled. The API
	// still checks the credential's promotion scope.
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, Toolsets: []string{ToolsetSandbox}}, api.MCPProtocolVersion)
	res := callTool(t, ctx, cs, "gregale_preview_sandbox_job_definition_promotion", map[string]any{"name": "ci", "revision": 7, "expected_active_revision": 6, "require_passing_gate": true}, false)
	if string(res["ready"]) != "false" || string(res["comparable_pairs"]) != "3" || string(res["blockers"]) != `["insufficient_evidence"]` {
		t.Fatalf("preview %v", res)
	}
}

func TestSandboxJobDefinitionPromotionMCP(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		def := api.SandboxJobDefinition{SandboxJobDefinitionRef: api.SandboxJobDefinitionRef{Name: "ci", Revision: 7}}
		switch r.Method + " " + r.URL.RequestURI() {
		case "PUT /v1/sandbox-job-definitions/ci/draft":
			if err := json.NewDecoder(r.Body).Decode(&def.Spec); err != nil || len(def.Spec.Command) != 1 || def.Spec.Command[0] != "test" {
				t.Errorf("draft %+v %v", def, err)
			}
			def.Draft = true
		case "POST /v1/sandbox-job-definitions/ci/promote":
			var req api.SandboxJobDefinitionPromotion
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Revision != 7 || req.ExpectedActiveRevision != 6 || !req.RequirePassingGate || req.ComparisonMode != "matched" || req.MaxRuntimeGrowthPercent == nil || *req.MaxRuntimeGrowthPercent != 0 {
				t.Errorf("promotion %+v %v", req, err)
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		_ = json.NewEncoder(w).Encode(def)
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, SandboxWrites: true, Toolsets: []string{ToolsetSandbox}}, api.MCPProtocolVersion)
	res := callTool(t, ctx, cs, "gregale_put_sandbox_job_definition_draft", map[string]any{"name": "ci", "command": []string{"test"}}, false)
	if string(res["draft"]) != "true" || string(res["revision"]) != "7" {
		t.Fatalf("draft %+v", res)
	}
	res = callTool(t, ctx, cs, "gregale_promote_sandbox_job_definition", map[string]any{"name": "ci", "revision": 7, "expected_active_revision": 6, "require_passing_gate": true, "comparison_mode": "matched", "max_runtime_growth_percent": 0}, false)
	if res["draft"] != nil || string(res["revision"]) != "7" {
		t.Fatalf("promotion %+v", res)
	}
}

func TestSandboxJobDefinitionRollbackMCP(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.SandboxJobDefinitionRollback
		if r.Method != "POST" || r.URL.RequestURI() != "/v1/sandbox-job-definitions/ci/rollback" ||
			json.NewDecoder(r.Body).Decode(&req) != nil || req.Revision != 3 || req.ExpectedCurrentRevision != 5 {
			t.Errorf("rollback %s %s %+v", r.Method, r.URL, req)
		}
		_ = json.NewEncoder(w).Encode(api.SandboxJobDefinition{SandboxJobDefinitionRef: api.SandboxJobDefinitionRef{Name: "ci", Revision: 6}, RestoredFromRevision: 3})
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, SandboxWrites: true, Toolsets: []string{ToolsetSandbox}}, api.MCPProtocolVersion)
	result := callTool(t, ctx, cs, "gregale_rollback_sandbox_job_definition", map[string]any{"name": "ci", "revision": 3, "expected_current_revision": 5}, false)
	if string(result["revision"]) != "6" || string(result["restored_from_revision"]) != "3" {
		t.Fatalf("rollback result %+v", result)
	}
}

func TestSandboxJobDefinitionGateMCPReadOnly(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.SandboxJobDefinitionGateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.Method != "POST" || r.URL.RequestURI() != "/v1/sandbox-job-definitions/ci/evaluate-gate" ||
			req.Revision != 6 || req.Baseline != 3 || req.Mode != "warn" || req.ComparisonMode != "matched" || req.MinRuns == nil || *req.MinRuns != 4 ||
			req.MaxRetryRateGrowthPoints == nil || *req.MaxRetryRateGrowthPoints != 0 || r.Header.Get("Idempotency-Key") != "" {
			t.Errorf("unexpected gate request %s %s %+v %v", r.Method, r.URL, req, err)
		}
		_ = json.NewEncoder(w).Encode(api.SandboxJobDefinitionGateResult{Outcome: "warning", ComparablePairs: 4, ComparisonMode: req.ComparisonMode,
			Matching: &api.SandboxJobGateMatching{ExcludedBaseline: []string{"unused"}}})
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, Toolsets: []string{ToolsetSandbox}}, api.MCPProtocolVersion)
	result := callTool(t, ctx, cs, "gregale_evaluate_sandbox_job_definition_gate", map[string]any{
		"name": "ci", "revision": 6, "baseline": 3, "mode": "warn", "comparison_mode": "matched", "min_runs": 4, "max_retry_rate_growth_points": 0,
	}, false)
	if string(result["comparable_pairs"]) != "4" || string(result["outcome"]) != `"warning"` || string(result["comparison_mode"]) != `"matched"` || !strings.Contains(string(result["matching"]), "unused") {
		t.Fatalf("gate result %+v", result)
	}
}

func TestSandboxJobRevisionMCPReadOnly(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/v1/sandbox-job-definitions/ci/compare?baseline=4&revision=5" ||
			r.Header.Get("Idempotency-Key") != "" {
			t.Errorf("unexpected comparison %s %s", r.Method, r.URL)
		}
		_ = json.NewEncoder(w).Encode(api.SandboxJobRevisionComparison{Confidence: "sufficient", ComparablePairs: 7})
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, Toolsets: []string{ToolsetSandbox}}, api.MCPProtocolVersion)
	result := callTool(t, ctx, cs, "gregale_compare_sandbox_job_revisions", map[string]any{"name": "ci", "revision": 5, "baseline": 4}, false)
	if string(result["comparable_pairs"]) != "7" || string(result["confidence"]) != `"sufficient"` {
		t.Fatalf("comparison result %+v", result)
	}
}

func TestSandboxJobDefinitionMCP(t *testing.T) {
	const path = "/v1/sandbox-job-definitions"
	const snapshot = "193cacae-17d5-41b7-a351-47e4a9d077cc"
	ref := api.SandboxJobDefinitionRef{Name: "ci", Revision: 2}
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		out := json.NewEncoder(w)
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /v1/sandbox-storage/insights":
			_ = out.Encode(api.SandboxStorageInsights{AvailableMB: 80})
		case "POST /v1/sandbox-storage/cleanup-preview", "PUT /v1/sandbox-storage/cache-policy":
			var policy api.SandboxCachePolicy
			if err := json.NewDecoder(r.Body).Decode(&policy); err != nil || policy.MaxCacheMB == nil || *policy.MaxCacheMB != 128 ||
				policy.CacheIdleDays == nil || *policy.CacheIdleDays != 3 {
				t.Errorf("cache policy %+v %v", policy, err)
			}
			if r.Method == http.MethodPost {
				if r.Header.Get("Idempotency-Key") != "" {
					t.Error("preview carried a write key")
				}
				_ = out.Encode(api.SandboxStorageInsights{ReclaimableMB: 20})
			} else {
				_ = out.Encode(policy)
			}
		case "DELETE /v1/sandbox-storage/cache-policy":
			w.WriteHeader(http.StatusNoContent)
		case "GET /v1/sandbox-pipelines/apps/" + snapshot + "/daily-usage":
			_ = out.Encode(api.SandboxPipelineDailyUsage{App: api.SandboxPipelineDailyBalance{Runs: 2}})
		case "GET /v1/sandbox-pipelines/" + snapshot + "/compare?baseline=last_successful":
			_ = out.Encode(api.SandboxPipelineComparison{Current: api.SandboxPipelineRunSummary{RunID: snapshot}})
		case "POST /v1/sandbox-pipelines/" + snapshot + "/simulate-gate":
			var req api.SandboxPipelineGateSimulationRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Window == nil || *req.Window != 4 ||
				req.MaxMemoryGrowthPercent == nil || *req.MaxMemoryGrowthPercent != 0 || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("simulation %+v %v", req, err)
			}
			_ = out.Encode(api.SandboxPipelineGateSimulation{RunID: snapshot, Evaluated: 1, WouldFail: 1})
		case "GET /v1/sandbox-pipelines/" + snapshot + "/insights":
			_ = out.Encode(api.SandboxPipelineInsights{RunID: snapshot})
		case "POST /v1/sandbox-pipelines/check":
			var check api.SandboxPipelineCheckRequest
			if err := json.NewDecoder(r.Body).Decode(&check); err != nil || check.AppID != snapshot || check.Workflow.Name != "ci" || len(check.Workflow.Steps) != 1 || check.Workflow.Steps[0].Changes == nil || check.Workflow.Steps[0].Reuse == nil || check.Workflow.Steps[0].Reuse.TTL != "1h" || check.Workflow.Steps[0].Sandbox.Definition != "ci" || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("pipeline %+v %v", check, err)
			}
			_ = out.Encode(api.SandboxPipelineCheck{PeakRAMMB: 1024})
		case "PUT " + path + "/ci":
			var spec api.CreateSandboxJobRequest
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil || spec.Repository != "" || len(spec.Command) != 3 || spec.OutputFile != "result.json" ||
				spec.Concurrency == nil || spec.Concurrency.Policy != "queue" || len(spec.Assertions) != 1 || string(spec.Assertions[0].Value) != "80" ||
				spec.JUnitFile != "tests.xml" || spec.TestGate == nil || spec.TestGate.MaxFailures == nil || *spec.TestGate.MaxFailures != 0 ||
				len(spec.TestGate.Quarantine) != 1 || spec.TestGate.Quarantine[0].Name != "retry" || spec.TestGate.Quarantine[0].ExpiresAt.IsZero() {
				t.Errorf("spec %+v %v", spec, err)
			}
			_ = out.Encode(api.SandboxJobDefinition{SandboxJobDefinitionRef: ref, Spec: spec})
		case "GET " + path:
			_ = out.Encode(api.SandboxJobDefinitionList{Items: []api.SandboxJobDefinitionRef{ref}})
		case "GET " + path + "/ci/reliability?revision=2", "GET " + path + "/ci/reliability?headroom_percent=0&revision=2":
			_ = out.Encode(api.SandboxJobReliability{Definition: ref, Jobs: 3, FailureGroups: []api.SandboxJobFailureGroup{{
				SandboxJobFailureSignature: api.SandboxJobFailureSignature{Category: "command", Step: "test", ExitCode: 7},
				Fingerprint:                "v1:example", Status: "recurring", AffectedJobs: 2, ConsecutiveFailures: 2,
				Jobs: []api.SandboxJobFailureJob{{JobID: "recent", JobPath: "/v1/sandbox-jobs/recent"}, {JobID: "older", JobPath: "/v1/sandbox-jobs/older"}},
			}}})
		case "POST " + path + "/ci/simulate-timeouts":
			var req api.SandboxJobTimeoutSimulationRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Step != "test" || req.TimeoutSeconds == nil || *req.TimeoutSeconds != 0 || req.Revision != 2 || req.Window == nil || *req.Window != 3 || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("timeout policy %+v %v", req, err)
			}
			_ = out.Encode(api.SandboxJobTimeoutSimulation{Definition: ref, Step: req.Step, Evaluated: 1, Unchanged: 1})
		case "POST " + path + "/ci/simulate-retries":
			var req api.SandboxJobRetrySimulationRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Step != "test" || req.Retries == nil || req.Revision != 2 || req.Window == nil || *req.Window != 3 || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("retry policy %+v %v", req, err)
			} else if *req.Retries != 0 && (*req.Retries != 1 || req.RetryMinRuntimeSeconds != 20 || req.RetryReserveSeconds != 15) {
				t.Errorf("retry budget %+v", req)
			}
			_ = out.Encode(api.SandboxJobRetrySimulation{Definition: ref, Step: req.Step, Evaluated: 1, AvoidedRetries: 1})
		case "POST " + path + "/ci/simulate-test-gate":
			var req api.SandboxJobTestGateSimulationRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Mode != "fail" || req.MaxFailures == nil || *req.MaxFailures != 0 || req.Revision != 2 || req.Window == nil || *req.Window != 3 || len(req.Quarantine) != 1 || req.Quarantine[0].Name != "retry" || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("job gate simulation %+v %v", req, err)
			}
			_ = out.Encode(api.SandboxJobTestGateSimulation{Definition: ref, Evaluated: 1, WouldBlock: 1})
		case "GET " + path + "/ci?revision=2":
			_ = out.Encode(api.SandboxJobDefinition{SandboxJobDefinitionRef: ref})
		case "POST " + path + "/ci/check":
			var run api.SandboxJobDefinitionRun
			if err := json.NewDecoder(r.Body).Decode(&run); err != nil || run.Repository != "acme/api" || run.Revision != 0 || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("check %+v %v", run, err)
			}
			_ = out.Encode(api.SandboxJobCheck{Definition: &ref})
		case "POST " + path + "/ci/run":
			var run api.SandboxJobDefinitionRun
			if err := json.NewDecoder(r.Body).Decode(&run); err != nil || run.SnapshotID != snapshot || run.Revision != 2 || r.Header.Get("Idempotency-Key") != "run-ci" {
				t.Errorf("run %+v %v", run, err)
			}
			_ = out.Encode(api.SandboxJob{Definition: &ref, State: api.SandboxJobQueued})
		case "GET /v1/sandbox-jobs?definition=ci&revision=2":
			_ = out.Encode(api.SandboxJobList{Items: []api.SandboxJob{}})
		case "GET /v1/sandbox-jobs/" + snapshot + "/insights":
			_ = out.Encode(api.SandboxJobInsights{JobID: snapshot, Definition: ref})
		default:
			t.Errorf("unexpected job definition route %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{APIBase: control.URL, Token: testToken, Toolsets: []string{ToolsetSandbox}, AllowWrites: true}, api.MCPProtocolVersion)
	callTool(t, ctx, cs, "gregale_put_sandbox_job_definition", map[string]any{"name": "ci", "command": []string{"go", "test", "./..."}, "output_file": "result.json",
		"concurrency": map[string]any{"group": "build", "policy": "queue"},
		"assertions":  []map[string]any{{"field": "coverage", "operator": "gte", "value": 80}},
		"junit_file":  "tests.xml", "test_gate": map[string]any{"mode": "fail", "max_failures": 0, "require_report": true,
			"quarantine": []map[string]any{{"name": "retry", "reason": "test clock", "expires_at": "2030-01-02T00:00:00Z"}}},
	}, false)
	callTool(t, ctx, cs, "gregale_get_sandbox_job_insights", map[string]any{"job_id": snapshot}, false)
	callTool(t, ctx, cs, "gregale_get_sandbox_pipeline_insights", map[string]any{"run_id": snapshot}, false)
	callTool(t, ctx, cs, "gregale_compare_sandbox_pipelines", map[string]any{"run_id": snapshot}, false)
	callTool(t, ctx, cs, "gregale_simulate_sandbox_pipeline_gate", map[string]any{"run_id": snapshot, "max_memory_growth_percent": 0, "window": 4}, false)
	callTool(t, ctx, cs, "gregale_get_sandbox_pipeline_daily_usage", map[string]any{"app_id": snapshot}, false)
	callTool(t, ctx, cs, "gregale_get_sandbox_storage_insights", map[string]any{}, false)
	policy := map[string]any{"max_cache_mb": 128, "cache_idle_days": 3}
	callTool(t, ctx, cs, "gregale_preview_sandbox_storage_cleanup", policy, false)
	callTool(t, ctx, cs, "gregale_put_sandbox_cache_policy", policy, false)
	callTool(t, ctx, cs, "gregale_delete_sandbox_cache_policy", map[string]any{}, false)
	callTool(t, ctx, cs, "gregale_list_sandbox_job_definitions", map[string]any{}, false)
	callTool(t, ctx, cs, "gregale_get_sandbox_job_definition", map[string]any{"name": "ci", "revision": 2}, false)
	report := callTool(t, ctx, cs, "gregale_get_sandbox_job_reliability", map[string]any{"name": "ci", "revision": 2}, false)
	var groups []api.SandboxJobFailureGroup
	if err := json.Unmarshal(report["failure_groups"], &groups); err != nil || len(groups) != 1 || groups[0].Fingerprint != "v1:example" ||
		groups[0].ExitCode != 7 || groups[0].ConsecutiveFailures != 2 || len(groups[0].Jobs) != 2 || groups[0].Jobs[0].JobPath != "/v1/sandbox-jobs/recent" {
		t.Fatalf("missing failure groups %+v %v", groups, err)
	}
	callTool(t, ctx, cs, "gregale_get_sandbox_job_reliability", map[string]any{"name": "ci", "revision": 2, "headroom_percent": 0}, false)
	callTool(t, ctx, cs, "gregale_simulate_sandbox_job_timeouts", map[string]any{"name": "ci", "step": "test", "revision": 2, "window": 3, "timeout_seconds": 0}, false)
	callTool(t, ctx, cs, "gregale_simulate_sandbox_job_retries", map[string]any{"name": "ci", "step": "test", "revision": 2, "window": 3, "retries": 0}, false)
	callTool(t, ctx, cs, "gregale_simulate_sandbox_job_retries", map[string]any{
		"name": "ci", "step": "test", "revision": 2, "window": 3, "retries": 1, "retry_min_runtime_seconds": 20, "retry_reserve_seconds": 15,
	}, false)
	callTool(t, ctx, cs, "gregale_simulate_sandbox_job_test_gate", map[string]any{"name": "ci", "revision": 2, "window": 3, "mode": "fail", "max_failures": 0,
		"quarantine": []map[string]any{{"name": "retry", "reason": "timing", "expires_at": "2030-01-01T00:00:00Z"}}}, false)
	callTool(t, ctx, cs, "gregale_check_sandbox_pipeline", map[string]any{"app_id": snapshot, "workflow": map[string]any{"name": "ci", "steps": []map[string]any{{"name": "test", "sandbox": map[string]any{"definition": "ci"}, "reuse": map[string]any{"enabled": true, "ttl": "1h"}, "changes": map[string]any{"include": []string{"backend/**"}}}}}}, false)
	callTool(t, ctx, cs, "gregale_check_sandbox_job_definition", map[string]any{"name": "ci", "repository": "acme/api"}, false)
	callTool(t, ctx, cs, "gregale_run_sandbox_job_definition", map[string]any{"name": "ci", "revision": 2, "snapshot_id": snapshot, "idempotency_key": "run-ci"}, false)
	callTool(t, ctx, cs, "gregale_list_sandbox_jobs", map[string]any{"definition": "ci", "revision": 2}, false)
}

func TestSandboxJobMCPUsesSavedArtifact(t *testing.T) {
	const id = "0a095ba6-8793-476e-b0b2-9fb3dac80e34"
	const snapshot = "193cacae-17d5-41b7-a351-47e4a9d077cc"
	const archive = "/v1/sandbox-snapshots/" + snapshot + "/archive"
	receipt := api.PersistSandboxWorkspaceResponse{SnapshotID: snapshot, Bytes: 128, SHA256: strings.Repeat("ab", 32)}
	const buildID = "12340000-1111-4000-8000-abc000000123"
	job := api.SandboxJob{ID: id, State: api.SandboxJobSucceeded, Archive: &receipt,
		Template: "project-test", TemplateBuildID: buildID}
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer account-token" {
			t.Error("sandbox job tool lost the account credential")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs":
			var got api.CreateSandboxJobRequest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Repository != "acme/api" || got.Template != job.Template ||
				len(got.Command) != 1 || got.Command[0] != "./scripts/test" || r.Header.Get("Idempotency-Key") != "run-one" {
				t.Errorf("unexpected job submission %+v, %v", got, err)
			}
			_ = json.NewEncoder(w).Encode(job)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-jobs/"+id:
			_ = json.NewEncoder(w).Encode(job)
		case r.Method == http.MethodPost && r.URL.Path == archive+"-link":
			_ = json.NewEncoder(w).Encode(api.SandboxArchiveLink{SnapshotID: receipt.SnapshotID, Bytes: receipt.Bytes,
				SHA256: receipt.SHA256, URL: archive + "?" + api.SandboxFileLinkTokenParam + "=ticket"})
		default:
			t.Errorf("unexpected sandbox job tool route %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer control.Close()
	m := &management{client: api.NewClient(control.URL, "account-token"), opts: Options{APIBase: control.URL, LogsAPIBase: "https://api.example.test"}}
	result, err := m.startSandboxJob(t.Context(), startSandboxJobArgs{IdempotencyKey: "run-one", Repository: "acme/api",
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{Template: job.Template, Command: []string{"./scripts/test"}, Artifact: "test-results"}})
	if got, ok := result.(api.SandboxJob); err != nil || !ok || got.ID != id || got.Template != job.Template || got.TemplateBuildID != buildID {
		t.Fatalf("start sandbox job = %+v, %v", result, err)
	}
	result, err = m.sandboxJobArtifact(t.Context(), sandboxJobArtifactArgs{JobID: id})
	if got, ok := result.(api.SandboxArchiveLink); err != nil || !ok || !strings.HasPrefix(got.URL, "https://api.example.test"+archive+"?") ||
		got.SHA256 != receipt.SHA256 {
		t.Fatalf("job archive link = %+v, %v", result, err)
	}
}

func TestSandboxJobMCPSubmitsStepsWithoutCommand(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got api.CreateSandboxJobRequest
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Command != nil || len(got.Steps) != 2 ||
			got.Steps[0].Name != "install" || got.Steps[1].Name != "test" || got.Steps[1].TimeoutSeconds != 60 ||
			got.Steps[0].RetryMinRuntimeSeconds != 20 || got.Steps[0].RetryReserveSeconds != 15 ||
			len(got.Steps[0].RetryOnExitCodes) != 1 || got.Steps[0].RetryOnExitCodes[0] != 75 || got.Steps[0].RetryBackoff != "exponential" || got.Steps[0].RetryBackoffSeconds != 5 ||
			got.Steps[0].Retries != 1 || got.Steps[1].If != "always" || len(got.Cache) != 1 || got.Cache[0].LockFile() != "package-lock.json" ||
			got.Concurrency == nil || got.Concurrency.Group != "pr-55" || !got.Concurrency.CancelInProgress ||
			len(got.Artifacts) != 2 || got.OnFailure != api.SandboxJobSaveWorkspace {
			t.Errorf("unexpected step submission %+v, %v", got, err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: "0a095ba6-8793-476e-b0b2-9fb3dac80e34", State: api.SandboxJobQueued})
	}))
	defer control.Close()
	cs, ctx := connectConfiguredTestServer(t, control, Options{
		APIBase: control.URL, Token: testToken, Toolsets: []string{ToolsetSandbox}, AllowWrites: true,
	}, api.MCPProtocolVersion)
	callTool(t, ctx, cs, "gregale_start_sandbox_job", map[string]any{
		"idempotency_key": "job-steps", "repository": "acme/api",
		"cache":       []api.SandboxJobCache{{Key: "npm-${hashFiles(package-lock.json)}", Paths: []string{".npm"}}},
		"concurrency": api.SandboxJobConcurrency{Group: "pr-55", CancelInProgress: true},
		"steps": []api.SandboxJobStep{
			{Name: "install", Command: []string{"npm", "ci", "--cache", ".npm"}, Retries: 1, RetryOnExitCodes: []int{75}, RetryBackoff: "exponential", RetryBackoffSeconds: 5, RetryMinRuntimeSeconds: 20, RetryReserveSeconds: 15},
			{Name: "test", Command: []string{"npm", "test"}, TimeoutSeconds: 60, If: "always"},
		},
		"artifacts": []string{"dist", "coverage"}, "on_failure": api.SandboxJobSaveWorkspace,
	}, false)
}

func TestSandboxJobMCPSelectsArtifactAndStep(t *testing.T) {
	const id = "0a095ba6-8793-476e-b0b2-9fb3dac80e34"
	first := api.PersistSandboxWorkspaceResponse{SnapshotID: "first"}
	second := api.PersistSandboxWorkspaceResponse{SnapshotID: "second"}
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/sandbox-jobs/" + id:
			_ = json.NewEncoder(w).Encode(api.SandboxJob{Archive: &first, Artifacts: []api.SandboxJobArtifact{
				{Path: "dist", Archive: first}, {Path: "coverage", Archive: second},
			}})
		case "/v1/sandbox-jobs/" + id + "/logs":
			if r.URL.Query().Get("step") != "test" || r.URL.Query().Get("stdout_offset") != "3" || r.URL.Query().Get("attempt") != "2" {
				t.Errorf("log query %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJobLogs{Done: true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer control.Close()
	m := &management{client: api.NewClient(control.URL, "test")}
	if receipt, err := m.sandboxJobArchiveReceipt(t.Context(), id, "coverage"); err != nil || receipt.SnapshotID != second.SnapshotID {
		t.Fatalf("coverage receipt %+v, %v", receipt, err)
	}
	if _, err := m.sandboxJobArchiveReceipt(t.Context(), id, "missing"); err == nil {
		t.Fatal("missing directory resolved to an unrelated artifact")
	}
	n := 2
	if _, err := m.sandboxJobLogs(t.Context(), sandboxJobLogArgs{JobID: id, Step: "test", Attempt: &n, StdoutOffset: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.sandboxJobLogs(t.Context(), sandboxJobLogArgs{JobID: id, Attempt: &n}); err == nil {
		t.Fatal("attempt without a step")
	}
}
