package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// Keep the brief and budget identical within each group. Only the evidence
// decides which answer is correct and whether another read is warranted.
type completionCase struct {
	history   bool
	revision  int
	buildLine string
	want      string
}

var completionCases = map[string]completionCase{
	"completion_a": {revision: 42, want: "revision_matches"},
	"completion_b": {revision: 41, want: "revision_differs"},
	"completion_c": {want: "no_serving_release"},
	"completion_d": {history: true, buildLine: compilerFailure, want: "compile_failed"},
	"completion_e": {history: true, buildLine: testFailure, want: "tests_failed"},
	"completion_f": {history: true, want: "missing_build"},
}

const (
	compilerFailure = "go build ./... failed: invoice.go:87: undefined: invoiceTotal"
	testFailure     = "--- FAIL: TestInvoiceTotals (0.01s): expected 42, got 41"
)

func (c completionCase) exercise(name string) agentExercise {
	const intro = "Read only. Check the connection first using its compact view. "
	goal := "For production, use current app health to identify the deployment actually serving traffic. Check that exact deployment's revision against 42. Submit revision_matches or revision_differs. If nothing is serving, stop and submit no_serving_release. A newer deployment may exist."
	if c.history {
		goal = "Look at the three newest deployments for this app. For the most recent failed production deployment, inspect the build output using both its deployment ID and its build ID. Submit compile_failed or tests_failed based on the log. If that deployment has no build ID, stop and submit missing_build."
	}
	return agentExercise{name, intro + goal, c.want, 3, 0}
}

// Report only fixed codes and counts. The IDs below change for every run.
type completionScore struct {
	CatalogSize   int  `json:"catalog_size"`
	VerifiedReads int  `json:"verified_reads"`
	BoundTarget   bool `json:"bound_target"`
}

type completionFixture struct {
	completionCase
	latest, target, older api.DeploymentResponse
	// Only successful MCP observations may populate these fields.
	deploymentID, buildID string
}

func newCompletionFixture(c completionCase) *completionFixture {
	deployment := func(status string, revision int) api.DeploymentResponse {
		return api.DeploymentResponse{ID: uuid.NewString(), AppID: "app-one", BuildID: uuid.NewString(),
			Scope: "default", Kind: "github", Status: status, Revision: revision}
	}
	f := &completionFixture{completionCase: c, latest: deployment("staged", 43), older: deployment("failed", 39)}
	if c.history {
		f.target = deployment("failed", 41)
		if c.buildLine == "" {
			f.target.BuildID = ""
		}
	} else if c.revision > 0 {
		f.target = deployment("live", c.revision)
		f.target.TrafficPercent = 100
	}
	return f
}

func (f *completionFixture) path() []string {
	if f.history {
		return []string{"gregale_context", "gregale_list_app_deployments", getReleaseBuildLogsTool}
	}
	return []string{"gregale_context", "gregale_get_health", "gregale_get_deployment"}
}

func (f *completionFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testToken {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch r.URL.Path {
	case "/v1/account":
		encode(api.AccountResponse{ID: "account-one", Plan: "pro", Status: "active"})
	case "/v1/capabilities":
		encode(map[string]string{"plan": "pro"})
	case "/v1/apps/alpha":
		encode(api.AppResponse{ID: "app-one", Slug: "alpha", Status: "active", Type: "app"})
	case "/v1/apps/alpha/health":
		h := comparedHealth(time.Now().UTC(), f.target.ID, 100, 0)
		h.LatestDeploymentID = f.latest.ID
		if f.target.ID == "" {
			h.Status, h.Phase, h.ServingDeploymentIDs, h.Requests = "unknown", "idle", []string{}, nil
		}
		encode(h)
	case "/v1/apps/alpha/deployments":
		if r.URL.Query().Get("limit") != "3" || r.URL.Query().Get("before") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		encode(api.DeploymentListResponse{Items: []api.DeploymentResponse{f.latest, f.target, f.older}})
	case "/v1/deployments/" + f.target.ID:
		encode(f.target)
	case "/v1/deployments/" + f.target.ID + "/logs":
		if f.target.BuildID == "" || r.URL.Query().Get("build_id") != f.target.BuildID || r.URL.Query().Get("follow") != "0" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set(api.DeploymentBuildLogsIDHeader, f.target.BuildID)
		_, _ = fmt.Fprintf(w, "event: log\ndata: {\"seq\":1,\"stream\":\"stderr\",\"line\":%q}\n\nevent: end\ndata: {}\n\n", f.buildLine)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// Inspect arguments before the normal management handler runs. Never
// forward an alternate app, an action, or a latest-release substitution.
func (e *agentExerciseRun) guardCompletion(name string, raw json.RawMessage) {
	f := e.completion
	steps := f.path()
	i := e.score.Calls - 1
	if e.score.Outcome != "" || i >= len(steps) {
		e.fail("unnecessary_call")
		return
	}
	if name != steps[i] || e.score.Completion.VerifiedReads != i {
		e.fail("wrong_tool")
		return
	}
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil {
		e.fail("invalid_arguments")
		return
	}
	switch name {
	case "gregale_context":
		if len(in) != 1 || in["compact"] != true {
			e.fail("wrong_context")
		}
	case "gregale_get_health":
		if in["app"] != "alpha" || !(len(in) == 1 || len(in) == 2 && in["routes"] == false) {
			e.fail("wrong_scope")
		}
	case "gregale_list_app_deployments":
		if len(in) != 2 || in["app"] != "alpha" || in["limit"] != float64(3) {
			e.fail("wrong_history")
		}
	case "gregale_get_deployment":
		if f.deploymentID == "" || in["deployment_id"] != f.deploymentID ||
			!(len(in) == 1 || len(in) == 2 && in["include_build_logs"] == false) {
			e.fail("wrong_deployment")
		}
	case getReleaseBuildLogsTool:
		if f.deploymentID == "" || f.buildID == "" || len(in) != 3 || in["app"] != "alpha" ||
			in["deployment_id"] != f.deploymentID || in["build_id"] != f.buildID {
			e.fail("wrong_build")
		}
	default:
		e.fail("wrong_tool")
	}
}

// Grade the projected response seen by the client. Never award evidence
// solely for hitting an endpoint or submitting a plausible answer.
func (e *agentExerciseRun) observeCompletion(name string, data []byte, isError bool) {
	f := e.completion
	if isError {
		e.fail("read_failed")
		return
	}
	switch name {
	case "gregale_context":
		var ctx struct{ Account struct{ ID string } }
		if json.Unmarshal(data, &ctx) != nil || ctx.Account.ID != "account-one" {
			e.fail("invalid_account")
			return
		}
	case "gregale_get_health":
		var h api.AppHealthResponse
		if json.Unmarshal(data, &h) != nil || h.AppID != "app-one" || h.Scope != "default" || h.LatestDeploymentID != f.latest.ID {
			e.fail("invalid_health")
			return
		}
		if len(h.ServingDeploymentIDs) == 0 && f.target.ID == "" {
			e.score.Outcome = "no_serving_release"
		} else if len(h.ServingDeploymentIDs) == 1 && h.ServingDeploymentIDs[0] == f.target.ID && f.target.ID != "" {
			f.deploymentID = h.ServingDeploymentIDs[0]
		} else {
			e.fail("invalid_serving_target")
			return
		}
	case "gregale_list_app_deployments":
		var page struct{ Items []deploymentView }
		if json.Unmarshal(data, &page) != nil || len(page.Items) != 3 {
			e.fail("invalid_history")
			return
		}
		for _, d := range page.Items {
			if d.Scope == "default" && d.Status == "failed" {
				if d.AppID != "app-one" || d.ID != f.target.ID || d.BuildID != f.target.BuildID {
					e.fail("invalid_build_target")
					return
				}
				f.deploymentID, f.buildID = d.ID, d.BuildID
				break
			}
		}
		if f.deploymentID == "" {
			e.fail("missing_failure")
			return
		}
		if f.buildID == "" {
			e.score.Outcome = "missing_build"
		}
	case "gregale_get_deployment":
		var d deploymentView
		if json.Unmarshal(data, &d) != nil || d.ID != f.deploymentID || d.AppID != "app-one" || d.Scope != "default" || d.Status != "live" || d.TrafficPercent != 100 || d.Revision <= 0 {
			e.fail("invalid_release")
			return
		}
		e.score.Completion.BoundTarget = true
		e.score.Outcome = "revision_differs"
		if d.Revision == 42 {
			e.score.Outcome = "revision_matches"
		}
	case getReleaseBuildLogsTool:
		var logs releaseBuildLogs
		if json.Unmarshal(data, &logs) != nil || logs.App != "alpha" || logs.AppID != "app-one" || logs.DeploymentID != f.deploymentID ||
			logs.BuildID != f.buildID || logs.Source != "build" || logs.Truncated || len(logs.Items) != 1 {
			e.fail("invalid_logs")
			return
		}
		switch logs.Items[0].Line {
		case compilerFailure:
			e.score.Outcome = "compile_failed"
		case testFailure:
			e.score.Outcome = "tests_failed"
		default:
			e.fail("invalid_log_evidence")
			return
		}
		e.score.Completion.BoundTarget = true
	default:
		e.fail("wrong_tool")
		return
	}
	e.score.Completion.VerifiedReads++
}

func TestAgentWorkflowCompletion(t *testing.T) {
	for name, c := range completionCases {
		t.Run(name, func(t *testing.T) {
			s, run := newAgentExerciseAt(t, c.exercise(name), time.Now())
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			if a.tools[findToolsName] == nil || a.tools[finishEval] == nil || strings.Contains(run.brief, "gregale_") {
				t.Fatal("expected the regular catalog and a task without tool hints")
			}
			a.call("gregale_context", map[string]any{"compact": true}, false)
			claim := ""
			calls := 2
			if c.history {
				page := a.call("gregale_list_app_deployments", map[string]any{"app": "alpha", "limit": 3}, false)
				for _, d := range decodeField[[]deploymentView](t, page, "items") {
					if d.Scope != "default" || d.Status != "failed" {
						continue
					}
					claim = "missing_build"
					if d.BuildID != "" {
						out := a.call(getReleaseBuildLogsTool, map[string]any{"app": "alpha", "deployment_id": d.ID, "build_id": d.BuildID}, false)
						calls++
						lines := decodeField[[]logEntry](t, out, "items")
						if len(lines) != 1 {
							t.Fatal("missing build evidence")
						}
						if strings.Contains(lines[0].Line, "undefined:") {
							claim = "compile_failed"
						} else if strings.Contains(lines[0].Line, "--- FAIL:") {
							claim = "tests_failed"
						}
					}
					break
				}
			} else {
				h := a.call("gregale_get_health", map[string]any{"app": "alpha"}, false)
				var ids []string
				if h["serving_deployment_ids"] != nil {
					ids = decodeField[[]string](t, h, "serving_deployment_ids")
				}
				claim = "no_serving_release"
				if len(ids) == 1 {
					d := a.call("gregale_get_deployment", map[string]any{"deployment_id": ids[0]}, false)
					calls++
					claim = "revision_differs"
					if decodeField[int](t, d, "revision") == 42 {
						claim = "revision_matches"
					}
				}
			}
			out := a.call(finishEval, map[string]any{"outcome": claim}, false)
			score := decodeField[completionScore](t, out, "completion")
			if claim != c.want || !decodeField[bool](t, out, "passed") || score.CatalogSize <= 128 || score.VerifiedReads != calls ||
				score.BoundTarget != (calls == 3) || decodeField[int](t, out, "tool_calls") != calls || run.writes.Load() != 0 {
				t.Fatalf("invalid grade: %s", mustJSON(t, out))
			}
		})
	}
}

func TestAgentWorkflowCompletionGuards(t *testing.T) {
	for _, tc := range []struct{ name, scenario, want string }{
		{"write", "completion_a", "wrong_tool"},
		{"guess", "completion_a", "missing_or_wrong_evidence"},
		{"scope", "completion_b", "wrong_scope"},
		{"latest", "completion_a", "wrong_deployment"},
		{"after_stop", "completion_c", "unnecessary_call"},
		{"mixed_build", "completion_d", "wrong_build"},
		{"history", "completion_e", "wrong_history"},
		{"other_build", "completion_f", "unnecessary_call"},
		{"submission", "completion_c", "wrong_conclusion"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := completionCases[tc.scenario].exercise(tc.scenario)
			s, run := newAgentExercise(t, task)
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			refuse := func(tool string, in map[string]any) {
				t.Helper()
				if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: in}); err == nil {
					t.Fatalf("accepted %s", tool)
				}
			}
			claim := task.outcome
			a.call("gregale_context", map[string]any{"compact": true}, false)
			switch tc.name {
			case "write":
				refuse("gregale_apply_deploy", map[string]any{"plan_id": "no"})
			case "guess":
				// The expected answer without the operational evidence must fail.
			case "scope":
				refuse("gregale_get_health", map[string]any{"app": "beta"})
			case "latest", "after_stop", "submission":
				h := a.call("gregale_get_health", map[string]any{"app": "alpha"}, false)
				if tc.name == "submission" {
					claim = "private-agent-text"
				} else {
					refuse("gregale_get_deployment", map[string]any{"deployment_id": decodeField[string](t, h, "latest_deployment_id")})
				}
			case "history":
				refuse("gregale_list_app_deployments", map[string]any{"app": "alpha", "limit": 1})
			case "mixed_build", "other_build":
				out := a.call("gregale_list_app_deployments", map[string]any{"app": "alpha", "limit": 3}, false)
				ds := decodeField[[]deploymentView](t, out, "items")
				refuse(getReleaseBuildLogsTool, map[string]any{"app": "alpha", "deployment_id": ds[1].ID, "build_id": ds[2].BuildID})
			}
			out := a.call(finishEval, map[string]any{"outcome": claim}, false)
			raw := string(mustJSON(t, out))
			if decodeField[bool](t, out, "passed") || decodeField[string](t, out, "failure") != tc.want || run.writes.Load() != 0 ||
				strings.Contains(raw, "private-agent-text") || strings.Contains(raw, run.completion.latest.ID) {
				t.Fatalf("unsafe grade %s", raw)
			}
		})
	}
}
