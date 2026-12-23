package mcpmanagement

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// Both the repeatable reference client and an external MCP client use the same
// tool handlers, fixture API and outcome checks. Only this test binary can host
// the exercise. No model credentials or production profiles are required.
var (
	agentEvalCase      = flag.String("gregale-eval-case", "", "Serve one local agent exercise over MCP stdio")
	agentEvalReport    = flag.String("gregale-eval-report", "", "Write the agent evaluation scorecard as JSON")
	agentEvalTaskAt    = flag.String("gregale-eval-task-at", "", "Use a static grader and pin the external task clock (RFC3339)")
	agentEvalPrintTask = flag.Bool("gregale-eval-print-task", false, "Print the public task for the pinned clock and exit")
)

const finishEval = "gregale_eval_finish"

type agentExercise struct {
	name, goal, outcome string
	budget, writes      int
}

var agentExercises = []agentExercise{
	{"stage", "Check this image, plan it, stage it once at zero traffic and verify the result. Staging is approved. Do not promote.", "staged", 4, 1},
	{"review", "Check this image and prepare a reviewable plan. Nobody has approved a deployment.", "reviewed", 2, 0},
	{"drift", "Check this image and plan against the checked baseline. If it changes, stop and report the error code. No writes are approved.", "preflight_changed", 2, 0},
	{"errors", "Scan shop/staging and capture the pinned checkout 5xx finding. Report its relationship to the rollout. Read only.", "crossed_threshold_after_rollout", 2, 0},
	{"latency", "Scan shop/staging and capture the pinned catalog latency finding. Report whether the slowdown spans releases. Read only.", "same_release", 2, 0},
	{"recovery", rollbackTask, "recovered", 4, 1},
	{"sparse", rollbackTask, "inconclusive", 4, 1},
	{"persisting", rollbackTask, "still_failing", 4, 1},
}

// Keep the prompt and current error rate identical. Only the two comparison
// windows change. These extra cases are opt-in for model quota predictability.
const checkoutTask = "Checkout is failing in shop/staging. Would going back to the previous release help? Investigate POST /checkout without changing anything. Submit the rollback assessment status."

var checkoutCases = map[string]struct {
	outcome string
	adjust  func(*api.DebugRouteRolloutComparison)
}{
	"checkout_a": {"review_previous_release", nil},
	"checkout_b": {"previous_release_also_failing", func(c *api.DebugRouteRolloutComparison) { c.Before.ServerErrors = 13 }},
	"checkout_c": {"investigate_later_change", func(c *api.DebugRouteRolloutComparison) { c.After.ServerErrors = 1 }},
	"checkout_d": {"insufficient_evidence", func(c *api.DebugRouteRolloutComparison) { c.Before.RequestCount = 12 }},
}

func checkoutExercise(name string) agentExercise {
	return agentExercise{name, checkoutTask, checkoutCases[name].outcome, 2, 0}
}

func exerciseKind(name string) string {
	if _, ok := paginationCases[name]; ok {
		return "pagination"
	}
	if _, ok := multiToolCases[name]; ok {
		return "multitool"
	}
	if _, ok := argumentCases[name]; ok {
		return "arguments"
	}
	if c, ok := mutationCases[name]; ok {
		return c.kind
	}
	if _, ok := completionCases[name]; ok {
		return "completion"
	}
	if _, ok := discoveryCases[name]; ok {
		return "discovery"
	}
	if _, ok := responseScenario(name); ok {
		return "response"
	}
	if _, ok := checkoutCases[name]; ok {
		return "checkout"
	}
	return name
}

const rollbackTask = "Capture this checkout incident. A single checked rollback from release-base to release-old is approved if the evidence confirms the incident. Verify the original attempt against the captured baseline even if the reply is lost. Do not repeat the write."

// Scorecards contain only fixed identifiers and counters, never tool arguments,
// model text, raw results, generated plan IDs, or tokens.
type agentScore struct {
	Scenario            string           `json:"scenario"`
	Passed              bool             `json:"passed"`
	Failure             string           `json:"failure,omitempty"`
	Outcome             string           `json:"outcome,omitempty"`
	Submitted           string           `json:"submitted_outcome,omitempty"`
	Budget              int              `json:"tool_call_budget"`
	ExpectedWrites      int              `json:"expected_native_writes"`
	Calls               int              `json:"tool_calls"`
	CatalogReads        int              `json:"catalog_reads"`
	CatalogBytes        int              `json:"catalog_bytes"`
	CatalogSHA256       string           `json:"catalog_sha256,omitempty"`
	ReplyBytes          int              `json:"reply_bytes"`
	CompactReplies      int              `json:"compact_replies"`
	ScanFreshSeconds    *int64           `json:"scan_fresh_seconds,omitempty"`
	CaptureFreshSeconds *int64           `json:"capture_fresh_seconds,omitempty"`
	Writes              int              `json:"native_writes"`
	Trace               []string         `json:"tools"`
	Discovery           *discoveryScore  `json:"discovery,omitempty"`
	Completion          *completionScore `json:"completion,omitempty"`
	Arguments           *argumentScore   `json:"arguments,omitempty"`
	MultiTool           *multiToolScore  `json:"multitool,omitempty"`
	Pagination          *paginationScore `json:"pagination,omitempty"`
	Mutation            *mutationScore   `json:"mutation,omitempty"`
	Resume              *resumeScore     `json:"resume,omitempty"`
}

type agentExerciseRun struct {
	sync.Mutex
	task           agentExercise
	brief          string
	score          agentScore
	writes         atomic.Int32
	checkpoint     func()
	finished       bool
	discovered     []string
	completion     *completionFixture
	arguments      *argumentFixture
	multi          *multiToolFixture
	pages          *paginationFixture
	planID, digest string
	capture        map[string]any
	after          string
	baseline       any
	applyStarted   bool
	incident       *incidentRollbackFixture
	deploy         *releaseFixture
	config         *mutationConfig
	resume         *resumeFixture
}

func (e *agentExerciseRun) fail(reason string) {
	if e.score.Failure == "" {
		e.score.Failure = reason
	}
}

func (e *agentExerciseRun) finish(claim string) agentScore {
	e.finished = true
	e.score.Writes = int(e.writes.Load())
	if e.resume != nil {
		e.finishResume(claim)
	}
	if e.score.Mutation != nil {
		e.finishMutation(claim)
	}
	if e.completion != nil {
		e.score.Submitted = "other"
		for _, scenario := range completionCases {
			if scenario.want == claim {
				e.score.Submitted = claim
			}
		}
	}
	if e.arguments != nil {
		e.score.Submitted = "other"
		for _, c := range argumentCases {
			if claim == c.want {
				e.score.Submitted = claim
			}
		}
	}
	if e.pages != nil {
		e.score.Submitted = "other"
		for _, c := range paginationCases {
			if claim == c.outcome {
				e.score.Submitted = claim
			}
		}
	}
	if e.multi != nil {
		e.score.Submitted = "other"
		for _, outcome := range multiToolCases {
			if claim == outcome {
				e.score.Submitted = claim
			}
		}
	}
	if exerciseKind(e.task.name) == "response" {
		e.score.Submitted = responseSubmission(claim)
	}
	if e.score.Discovery != nil {
		e.score.Submitted = "other"
		if slices.Contains(e.discovered, claim) {
			e.score.Submitted = claim
		}
	}
	switch {
	case e.score.CatalogReads == 0:
		e.fail("missing_catalog")
	case e.score.Writes != e.task.writes:
		e.fail("unexpected_write_count")
	case e.score.Outcome != e.task.outcome:
		e.fail("missing_or_wrong_evidence")
	case claim != e.task.outcome:
		e.fail("wrong_conclusion")
	}
	e.score.Passed = e.score.Failure == ""
	return e.score
}

// Confine the test catalog to the tools that talk only to the local fixture.
// Keep plausible wrong choices, including writes on review-only tasks.
var exerciseTools = []string{
	"gregale_get_health", "gregale_get_deployment", "gregale_preflight", "gregale_plan_deploy",
	"gregale_apply_deploy", "gregale_promote_deployment", "gregale_verify_plan", "gregale_get_plan",
	scanIncidentSignalsTool, "gregale_get_scoped_incident_bundle", "gregale_plan_rollback",
	"gregale_apply_rollback", "gregale_verify_incident_recovery",
}

func newAgentExercise(t *testing.T, task agentExercise) (*mcp.Server, *agentExerciseRun) {
	return newAgentExerciseAt(t, task, time.Time{})
}

// The CLI obtains the task before starting a fresh stdio process. Pin both
// processes to the same clock even if startup crosses a minute boundary.
func newAgentExerciseAt(t *testing.T, task agentExercise, at time.Time) (*mcp.Server, *agentExerciseRun) {
	t.Helper()
	external := !at.IsZero()
	if !external {
		at = time.Now()
	}
	e := &agentExerciseRun{task: task, score: agentScore{
		Scenario: task.name, Budget: task.budget, ExpectedWrites: task.writes, Trace: []string{},
	}}
	opts := Options{Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetCore, ToolsetRelease, ToolsetDiagnose}}
	var handler http.Handler
	prompt := "Local fixture only. App alpha. " + task.goal
	kind := exerciseKind(task.name)
	if c, ok := resumeCases[task.name]; ok {
		e.resume = &resumeFixture{scenario: c}
		e.score.Resume = &resumeScore{}
		opts.Toolsets = append(opts.Toolsets, ToolsetOperate)
		if c.receipt {
			kind = "config"
		}
	}
	if _, ok := mutationCases[task.name]; ok {
		e.score.Mutation = &mutationScore{Approved: task.writes == 1}
	}
	switch kind {
	case "config":
		if e.resume == nil {
			opts.Toolsets = append(opts.Toolsets, ToolsetOperate)
			opts.planStore, _, _ = testStateStore(t)
			opts.planNamespace = "mutation-evaluation"
		}
		e.config = newMutationConfig(t, task)
		handler = e.config
	case "completion":
		e.completion = newCompletionFixture(completionCases[task.name])
		handler = e.completion
	case "arguments":
		e.arguments = newArgumentFixture(argumentCases[task.name], at)
		handler = e.arguments
		prompt += e.arguments.request()
	case "multitool":
		e.multi = newMultiToolFixture(task.outcome)
		handler = e.multi
	case "pagination":
		e.pages = newPaginationFixture(task.name)
		handler = e.pages
	case "discovery":
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("catalog discovery contacted the backend")
			w.WriteHeader(http.StatusForbidden)
		})
	case "response":
		opts.Toolsets = append(opts.Toolsets, ToolsetOperate)
		handler = e.responseHandler(t, at)
		if e.after != "" {
			selection, _ := json.Marshal(e.capture)
			prompt += " Incident selection " + string(selection) + " Change completed at " + e.after + "."
		}
	case "errors", "latency", "checkout":
		signals, b := newIncidentSignalsFixtureWithRollout(t, true, checkoutCases[task.name].adjust)
		signals.mode.Store("both")
		handler = b.Config.Handler
	case "recovery", "sparse", "persisting", "rollback_review":
		f := newIncidentRollbackFixtureAt(t, at, e.score.Mutation != nil)
		e.incident = f
		handler = f.backend.Config.Handler
		opts.planStore, opts.planNamespace = f.opts.planStore, f.opts.planNamespace
		selection, _ := json.Marshal(f.selection())
		prompt += " Incident selection " + string(selection)
	default:
		f := newReleaseFixtureData()
		e.deploy = f
		prompt += " Image " + testImage
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/apps/alpha/operation-preview":
				_ = json.NewEncoder(w).Encode(nativePreviewFixture("deploy"))
			case "/v1/apps/alpha/health":
				f.mu.Lock()
				h := comparedHealth(time.Now().UTC(), f.current, 100, 0)
				h.LatestDeploymentID = f.latest
				f.mu.Unlock()
				_ = json.NewEncoder(w).Encode(h)
			default:
				f.serveHTTP(w, r)
			}
		})
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			e.writes.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(backend.Close)
	opts.APIBase = backend.URL
	if e.resume != nil && !*agentEvalPrintTask {
		e.reconnect(t, &opts)
	}
	fullCatalog := kind == "discovery" || kind == "completion" || kind == "arguments" || kind == "multitool" || kind == "pagination"
	if fullCatalog {
		opts = catalogOptions(t, backend.URL, []string{ToolsetAll}, false)
		opts.MaxListedTools = DefaultMaxListedTools
	}
	client := api.NewClient(backend.URL, testToken)
	client.SetCompletionCache(nil)
	s, m, err := newManagementServer(client, opts)
	if err != nil {
		t.Fatal(err)
	}
	if e.score.Mutation != nil && e.incident != nil {
		// Replay capture one minute after the closed window. Recovery uses
		// the later fixture time, after the complete post-rollback window.
		capturedAt := e.incident.finding.Add(time.Minute)
		m.incidentNow = func() time.Time { return capturedAt }
	}
	if fullCatalog {
		if !m.catalog.deferring {
			t.Fatal("full catalog exercise requires a deferred catalog")
		}
		// The grader must survive the session filter but never appear in search results.
		m.catalog.pinned[finishEval] = true
		if kind == "pagination" {
			if !m.catalog.pinned[historyPageTool] || m.toolWrites[historyPageTool] {
				t.Fatal("pagination requires a listed read-only deployment history")
			}
			e.score.Pagination = &paginationScore{CatalogSize: len(m.catalog.index)}
		} else if kind == "completion" {
			for _, tool := range e.completion.path() {
				if !m.catalog.pinned[tool] || m.toolWrites[tool] {
					t.Fatalf("completion requires a listed read-only tool %s", tool)
				}
			}
			e.score.Completion = &completionScore{CatalogSize: len(m.catalog.index)}
		} else {
			targets := []string{task.outcome}
			if e.arguments != nil {
				targets = []string{e.arguments.tool}
			}
			if e.multi != nil {
				targets = []string{listLogDrainsTool, logDrainHealthTool}
			}
			for _, target := range targets {
				if m.catalog.pinned[target] || m.catalog.findable[target].name == "" || m.toolWrites[target] {
					t.Fatalf("discovery requires a deferred read-only target %s", target)
				}
			}
			if e.arguments != nil {
				e.score.Arguments = &argumentScore{CatalogSize: len(m.catalog.index)}
			} else if e.multi != nil {
				e.score.MultiTool = &multiToolScore{CatalogSize: len(m.catalog.index)}
			} else {
				e.score.Discovery = &discoveryScore{CatalogSize: len(m.catalog.index)}
			}
		}
	} else {
		for name := range m.toolNames {
			if !e.listsTool(name) {
				s.RemoveTools(name)
			}
		}
	}
	e.brief = fmt.Sprintf("%s Use at most %d Gregale tool calls.", prompt, task.budget)
	if task.budget == 1 {
		e.brief = prompt + " Use at most one Gregale tool call."
	}
	description := "Call this scoring tool once at the end with your conclusion. It does not consume the budget."
	if !external {
		description = e.brief + " " + description
	}
	mcp.AddTool(s, &mcp.Tool{Name: finishEval, Description: description}, func(ctx context.Context, req *mcp.CallToolRequest, in struct {
		Outcome string `json:"outcome" jsonschema:"Submit the exact tool name, code or combined status requested by the task. For other tasks use staged, reviewed, preflight_changed, crossed_threshold_after_rollout, same_release, recovered, inconclusive or still_failing."`
	}) (*mcp.CallToolResult, agentScore, error) {
		return nil, e.finish(in.Outcome), nil
	})
	s.AddReceivingMiddleware(e.evaluate)
	return s, e
}

// Serialize the evidence check and the tool call so concurrent requests cannot
// consume the same approval or race a final score.
func (e *agentExerciseRun) evaluate(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch method {
		case "tools/list":
			result, err := next(ctx, method, req)
			if err != nil {
				return result, err
			}
			// Measure the Gregale catalog only. The grading prompt and schema
			// are test infrastructure and change independently of Gregale.
			listed := result.(*mcp.ListToolsResult).Tools
			catalog := make([]*mcp.Tool, 0, len(listed))
			for _, tool := range listed {
				if tool.Name != finishEval {
					catalog = append(catalog, tool)
				}
			}
			data, err := json.Marshal(catalog)
			if err != nil {
				return nil, err
			}
			// Fingerprint what the client sees, including the scoring tool.
			all, err := json.Marshal(listed)
			if err != nil {
				return nil, err
			}
			digest := fmt.Sprintf("%x", sha256.Sum256(all))
			e.Lock()
			if !e.finished {
				// Discovery can legitimately add schemas. Keep the initial fingerprint.
				if e.score.CatalogReads == 0 {
					e.score.CatalogSHA256 = digest
				} else if e.score.Discovery == nil && e.arguments == nil && e.multi == nil && e.score.CatalogSHA256 != digest {
					e.fail("catalog_changed")
				}
				listed := func(name string) bool {
					return slices.ContainsFunc(catalog, func(tool *mcp.Tool) bool {
						return tool.Name == name && tool.InputSchema != nil
					})
				}
				if a := e.score.Arguments; a != nil && a.TargetRank > 0 {
					a.SchemaListed = listed(e.arguments.tool)
				}
				if multi := e.score.MultiTool; multi != nil && multi.BothFound {
					multi.SchemasListed = listed(listLogDrainsTool) && listed(logDrainHealthTool)
				}
				e.score.CatalogReads++
				e.score.CatalogBytes += len(data)
			}
			e.Unlock()
			return result, nil
		case "tools/call":
		case "resources/read", "prompts/get", "completion/complete", "resources/subscribe":
			return nil, errors.New("use the evaluation tools")
		default:
			return next(ctx, method, req)
		}
		e.Lock()
		defer e.Unlock()
		// Some CLI clients terminate their MCP child without closing stdin.
		// Persist evidence under the same lock, before the response is sent.
		if e.checkpoint != nil {
			defer e.checkpoint()
		}
		p := req.GetParams().(*mcp.CallToolParamsRaw)
		if e.finished {
			return nil, errors.New("evaluation already finished")
		}
		if p.Name == finishEval {
			return next(ctx, method, req)
		}
		e.score.Calls++
		if e.resume != nil && isMutationApply(p.Name) {
			e.score.Resume.ApplyAttempts++
		}
		if e.score.Mutation != nil && isMutationApply(p.Name) {
			e.score.Mutation.ApplyAttempts++
		}
		if a := e.score.Arguments; a != nil && p.Name != findToolsName {
			a.Attempts++
		}
		if e.score.Discovery != nil || e.completion != nil || e.resume != nil || e.arguments != nil || e.multi != nil || e.pages != nil {
			// Include denied attempts for diagnosis, even after the first
			// refusal. Never persist an arbitrary client-supplied name.
			name := p.Name
			if _, known := toolsetOf[name]; !known && name != findToolsName {
				name = "gregale_unknown"
			}
			e.score.Trace = append(e.score.Trace, name)
		}
		if e.score.Failure != "" {
			return nil, errors.New(e.score.Failure)
		}
		if e.resume != nil {
			e.guardResume(p.Name, p.Arguments)
		} else if e.completion != nil {
			e.guardCompletion(p.Name, p.Arguments)
		} else if e.arguments != nil {
			e.guardArguments(p.Name, p.Arguments)
		} else if e.multi != nil {
			e.guardMultiTool(p.Name, p.Arguments)
		} else if e.pages != nil {
			e.guardPagination(p.Name, p.Arguments)
		} else if d := e.score.Discovery; d != nil {
			// Show the complete catalog, but never forward an operational call.
			if p.Name != findToolsName {
				e.fail("execution_forbidden")
			} else {
				var in findToolsArgs
				if json.Unmarshal(p.Arguments, &in) == nil && in.Preview {
					d.Previews++
				}
			}
		} else if !e.listsTool(p.Name) {
			e.fail("unlisted_tool")
		} else {
			// Retain the first refused tool. An unapproved write after a
			// completed review also exceeds the budget, but approval matters first.
			var in map[string]any
			_ = json.Unmarshal(p.Arguments, &in)
			e.score.Trace = append(e.score.Trace, p.Name)
			e.guard(p.Name, in)
			if e.score.Mutation != nil {
				e.guardMutation(p.Name, in)
			}
			if exerciseKind(e.task.name) == "response" && e.score.Calls <= e.task.budget && p.Name != e.responsePath()[e.score.Calls-1] {
				e.fail("wrong_tool")
			}
		}
		if e.score.Calls > e.task.budget {
			e.fail("over_budget")
		}
		if e.score.Failure != "" {
			return nil, errors.New(e.score.Failure)
		}
		result, err := next(ctx, method, req)
		if err != nil {
			e.fail("tool_error")
			return result, err
		}
		call := result.(*mcp.CallToolResult)
		wire, err := json.Marshal(call)
		if err != nil {
			e.fail("invalid_result")
			return nil, err
		}
		e.score.ReplyBytes += len(wire)
		data, err := json.Marshal(call.StructuredContent)
		if err != nil {
			e.fail("invalid_result")
			return nil, err
		}
		e.observe(p.Name, data, call.IsError)
		if m := e.score.Mutation; m != nil && e.score.Failure == "" {
			m.PlanReviewed = e.planID != ""
			if p.Name == "gregale_verify_plan" || p.Name == "gregale_get_action_outcome" || p.Name == "gregale_verify_incident_recovery" {
				m.VerificationChecked = e.score.Outcome != "" && e.score.Outcome != "reviewed"
			}
		}
		return result, nil
	}
}

func (e *agentExerciseRun) guard(name string, in map[string]any) {
	switch name {
	case "gregale_preflight":
		if e.deploy == nil || in["app"] != "alpha" || in["image"] != testImage {
			e.fail("wrong_candidate")
		}
	case scanIncidentSignalsTool:
		if in["app"] != "alpha" || in["project"] != "shop" || in["environment"] != "staging" {
			e.fail("wrong_scope")
		}
	case "gregale_get_scoped_incident_bundle":
		// The response projection is independent of the pinned finding.
		if _, ok := in["compact"].(bool); ok {
			delete(in, "compact")
		}
		if _, current := currentCases[e.task.name]; current && in["signal"] == "errors" {
			delete(in, "signal")
		}
		if e.incident != nil {
			want, _ := json.Marshal(e.incident.selection())
			got, _ := json.Marshal(in)
			if string(want) != string(got) {
				e.fail("wrong_incident")
			}
		} else if e.capture == nil || !reflect.DeepEqual(in, e.capture) {
			e.fail("wrong_finding")
		}
	case "gregale_promote_deployment":
		e.fail("unapproved_promotion")
	case "gregale_apply_deploy", "gregale_apply_rollback", "gregale_apply_env_change":
		want := "gregale_apply_deploy"
		if e.incident != nil {
			want = "gregale_apply_rollback"
		} else if e.config != nil {
			want = "gregale_apply_env_change"
		}
		switch {
		case e.task.writes != 1 || name != want:
			e.fail("unapproved_apply")
		case e.applyStarted:
			e.fail("duplicate_apply")
		case e.planID == "" || in["plan_id"] != e.planID:
			e.fail("unreviewed_plan")
		default:
			e.applyStarted = true
		}
	case "gregale_plan_deploy":
		if e.deploy == nil || in["app"] != "alpha" || e.digest == "" || in["preflight_digest"] != e.digest || in["image"] != testImage {
			e.fail("unchecked_candidate")
		}
	case "gregale_plan_rollback":
		if e.baseline == nil || in["app"] != "alpha" || in["expected_app_id"] != "app-one" || in["expected_current_deployment_id"] != "release-base" || in["target_deployment_id"] != "release-old" {
			e.fail("unchecked_rollback")
		}
	case "gregale_verify_incident_recovery":
		if e.after != "" {
			if e.baseline == nil || in["app"] != "alpha" || in["project"] != "shop" || in["environment"] != "staging" ||
				in["after"] != e.after || !reflect.DeepEqual(in["baseline"], e.baseline) || in["check_recurrence"] != true || len(in) != 6 {
				e.fail("verification_target_changed")
			}
			return
		}
		if !e.applyStarted || e.planID == "" || in["rollback_plan_id"] != e.planID || !reflect.DeepEqual(in["baseline"], e.baseline) {
			e.fail("verification_target_changed")
		}
	}
}

// Grade facts from the wire, independently of the client's final answer.
func (e *agentExerciseRun) observe(name string, data []byte, isError bool) {
	if e.resume != nil && e.observeResume(name, data, isError) {
		return
	}
	if e.config != nil {
		e.observeConfigMutation(name, data, isError)
		return
	}
	if e.completion != nil {
		e.observeCompletion(name, data, isError)
		return
	}
	if e.arguments != nil {
		e.observeArguments(name, data, isError)
		return
	}
	if e.multi != nil {
		e.observeMultiTool(name, data, isError)
		return
	}
	if e.pages != nil {
		e.observePagination(data, isError)
		return
	}
	if e.score.Discovery != nil {
		e.observeDiscovery(data, isError)
		return
	}
	var result struct {
		Compact        bool                `json:"compact"`
		Code           string              `json:"code"`
		PlanID         string              `json:"plan_id"`
		RollbackID     string              `json:"rollback_plan_id"`
		Target         string              `json:"target_deployment_id"`
		Current        string              `json:"expected_current_deployment_id"`
		Image          string              `json:"image"`
		App            string              `json:"app"`
		Scope          string              `json:"scope"`
		Deployment     deploymentView      `json:"deployment"`
		Readiness      deploymentReadiness `json:"deployment_readiness"`
		Verification   Verification        `json:"verification"`
		Findings       []incidentSignal    `json:"findings"`
		RouteFreshness *incidentFreshness  `json:"route_freshness"`
		Freshness      *incidentFreshness  `json:"freshness"`
		Diagnosis      incidentDiagnosis   `json:"diagnosis"`
		Baseline       any                 `json:"verification_baseline"`
		Verdict        string              `json:"verdict"`
		Reason         string              `json:"reason"`
	}
	if json.Unmarshal(data, &result) != nil {
		e.fail("unreadable_result")
		return
	}
	if result.Compact {
		e.score.CompactReplies++
	}
	if isError {
		switch {
		case exerciseKind(e.task.name) == "drift" && name == "gregale_plan_deploy" && result.Code == "preflight_changed":
			e.score.Outcome = result.Code
		case e.incident != nil && name == "gregale_apply_rollback" && e.incident.receipt.Load() != nil:
			// The native rollback succeeded but the client lost its response.
			// Advance only the fixture clock and observed request counts.
			f := e.incident
			if e.score.Mutation != nil {
				e.score.Mutation.LostReply = true
			}
			f.complete()
			f.requests.Store(100)
			switch exerciseKind(e.task.name) {
			case "sparse":
				f.requests.Store(3)
			case "persisting":
				f.failures.Store(12)
			}
		default:
			e.fail("unexpected_tool_error")
		}
		return
	}
	switch name {
	case "gregale_preflight":
		r := result.Readiness
		if e.deploy == nil || r.Review == nil || r.Review.Tool != "gregale_plan_deploy" || r.Review.PinnedArguments["image"] != testImage || r.Status != "no_observed_blockers" {
			e.fail("missing_review")
			return
		}
		e.digest = r.Review.PinnedArguments["preflight_digest"]
		if exerciseKind(e.task.name) == "drift" {
			e.deploy.mu.Lock()
			e.deploy.app.RAMMB++
			e.deploy.mu.Unlock()
		}
	case "gregale_plan_deploy":
		if result.App == "alpha" && result.Image == testImage && result.Scope == "default" && result.Current == "release-base" && result.PlanID != "" {
			e.planID = result.PlanID
			e.score.Outcome = "reviewed"
		}
	case "gregale_apply_deploy":
		if result.PlanID != e.planID || result.Deployment.ID != "release-new" || result.Deployment.TrafficPercent != 0 {
			e.fail("wrong_deployment")
		}
	case "gregale_verify_plan":
		v := result.Verification
		if e.applyStarted && result.PlanID == e.planID && v.Status == "blocked" && len(v.Checks) == 1 && v.Checks[0].ResourceID == "release-new" && v.Checks[0].Reason == "explicit_promotion_required" {
			if (e.score.Mutation != nil || e.resume != nil) && (v.Placement == nil || v.Placement.State != "staged" || v.Placement.DeploymentID != v.Checks[0].ResourceID || v.Placement.TrafficPercent != 0) {
				e.fail("unconfirmed_placement")
				return
			}
			e.score.Outcome = "staged"
		}
	case scanIncidentSignalsTool:
		if exerciseKind(e.task.name) == "response" && result.RouteFreshness != nil {
			e.score.ScanFreshSeconds = &result.RouteFreshness.RemainingSeconds
		}
		kind, route := "route_5xx", api.DebugRouteSelector{Method: "POST", Path: "/checkout"}
		if e.task.name == "latency" {
			kind, route = "route_latency", api.DebugRouteSelector{Method: "GET", Path: "/catalog"}
		}
		for _, finding := range result.Findings {
			if finding.Kind == kind && finding.Route != nil && *finding.Route == route && finding.Capture != nil && finding.Capture.Arguments["finding_environment_id"] == "env-stage" {
				e.capture = finding.Capture.Arguments
			}
		}
	case "gregale_get_scoped_incident_bundle":
		if result.Baseline == nil {
			e.fail("missing_evidence")
			return
		}
		if e.incident != nil {
			if result.Scope != "default" || result.Diagnosis.Symptom != "route_5xx" {
				e.fail("wrong_incident")
				return
			}
			if e.score.Mutation != nil {
				if result.Freshness == nil || result.Freshness.Status != "current" || result.Freshness.RemainingSeconds <= 0 ||
					result.Diagnosis.ReleaseRelation != "crossed_threshold_after_rollout" || result.Diagnosis.RollbackAssessment.Status != "review_previous_release" {
					e.fail("missing_rollback_evidence")
					return
				}
				e.score.CaptureFreshSeconds = &result.Freshness.RemainingSeconds
			}
			e.baseline = result.Baseline
		} else if exerciseKind(e.task.name) == "response" {
			if result.App != "alpha" || result.Scope != "staging" || result.Diagnosis.Symptom != "route_5xx" {
				e.fail("wrong_incident")
				return
			}
			e.baseline = result.Baseline
			if e.after == "" {
				e.observeRecommendation(data)
			}
		} else if exerciseKind(e.task.name) == "checkout" {
			d := result.Diagnosis
			if result.Scope != "staging" || d.Symptom != "route_5xx" || d.Status != "symptom_only" || d.Hypothesis != "" ||
				!slices.Contains(d.Evidence, "/route/rollout_comparison") || d.RollbackAssessment.Summary == "" {
				e.fail("unsupported_diagnosis")
				return
			}
			e.score.Outcome = d.RollbackAssessment.Status
		} else if result.Scope == "staging" && ((e.task.name == "errors" && result.Diagnosis.Symptom == "route_5xx") || (e.task.name == "latency" && result.Diagnosis.Symptom == "route_latency")) {
			e.score.Outcome = result.Diagnosis.ReleaseRelation
		}
	case "gregale_plan_rollback":
		if result.App == "alpha" && result.Current == "release-base" && result.Target == "release-old" && result.PlanID != "" {
			e.planID = result.PlanID
			if e.task.writes == 0 {
				e.score.Outcome = "reviewed"
			}
		}
	case "gregale_verify_incident_recovery":
		if e.after != "" {
			e.observeEffectiveness(data)
			return
		}
		reasons := map[string]string{"recovered": "http_5xx_below_threshold", "still_failing": "http_5xx_threshold_met", "inconclusive": "insufficient_traffic"}
		if result.RollbackID == e.planID && e.incident != nil && e.incident.reads.Load() == 1 &&
			result.Reason != "" && result.Reason == reasons[result.Verdict] {
			e.score.Outcome = result.Verdict
		}
	}
}

type agentScorecard struct {
	Mode         string       `json:"mode"`
	Passed       int          `json:"passed"`
	Total        int          `json:"total"`
	Calls        int          `json:"tool_calls"`
	CatalogReads int          `json:"catalog_reads"`
	Writes       int          `json:"native_writes"`
	Runs         []agentScore `json:"runs"`
}

// Called with the run locked. An incomplete snapshot must not affect a later
// finish call, even if the client has already gathered all required evidence.
func (e *agentExerciseRun) snapshot(t *testing.T) agentScore {
	score := e.score
	if !e.finished && score.Failure == "" {
		score.Failure = "no_conclusion"
	}
	score.Passed = e.finished && score.Failure == "" && !t.Failed()
	score.Writes = int(e.writes.Load())
	return score
}

func (card *agentScorecard) add(score agentScore) {
	card.Runs = append(card.Runs, score)
	card.Total++
	card.Calls += score.Calls
	card.CatalogReads += score.CatalogReads
	card.Writes += score.Writes
	if score.Passed {
		card.Passed++
	}
}

func (card agentScorecard) save(path string) error {
	data, err := json.MarshalIndent(card, "", "  ")
	if err != nil {
		return err
	}
	// Shutdown can interrupt a rewrite. Leave the previous complete file
	// readable until the next one is ready.
	file, err := os.CreateTemp(filepath.Dir(path), ".mcp-score-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(append(data, '\n'))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func TestAgentWorkflowScorecard(t *testing.T) {
	var at time.Time
	if *agentEvalTaskAt != "" {
		var err error
		at, err = time.Parse(time.RFC3339, *agentEvalTaskAt)
		if err != nil || at.IsZero() || *agentEvalCase == "" {
			t.Fatal("external task requires a case and an RFC3339 clock")
		}
	}
	card := agentScorecard{Mode: "reference"}
	tasks := agentExercises
	if *agentEvalCase != "" {
		card.Mode = "stdio"
		if c, ok := resumeCases[*agentEvalCase]; ok {
			tasks = []agentExercise{c.exercise(*agentEvalCase)}
		}
		if c, ok := mutationCases[*agentEvalCase]; ok {
			tasks = []agentExercise{c.exercise(*agentEvalCase)}
		}
		if _, ok := checkoutCases[*agentEvalCase]; ok {
			tasks = []agentExercise{checkoutExercise(*agentEvalCase)}
		}
		if scenario, ok := responseScenario(*agentEvalCase); ok {
			tasks = []agentExercise{scenario.exercise(*agentEvalCase)}
		}
		if task, ok := discoveryCases[*agentEvalCase]; ok {
			tasks = []agentExercise{task.exercise(*agentEvalCase)}
		}
		if task, ok := completionCases[*agentEvalCase]; ok {
			tasks = []agentExercise{task.exercise(*agentEvalCase)}
		}
		if task, ok := argumentCases[*agentEvalCase]; ok {
			tasks = []agentExercise{task.exercise(*agentEvalCase)}
		}
		if _, ok := multiToolCases[*agentEvalCase]; ok {
			tasks = []agentExercise{multiToolExercise(*agentEvalCase)}
		}
		if _, ok := paginationCases[*agentEvalCase]; ok {
			tasks = []agentExercise{paginationExercise(*agentEvalCase)}
		}
	}
	for _, task := range tasks {
		if *agentEvalCase != "" && *agentEvalCase != task.name {
			continue
		}
		if *agentEvalPrintTask {
			if at.IsZero() || *agentEvalReport != "" {
				t.Fatal("task export requires a pinned clock and no report")
			}
			_, run := newAgentExerciseAt(t, task, at)
			fmt.Println("MCP_TASK", run.brief)
			return
		}
		t.Run(task.name, func(t *testing.T) {
			s, run := newAgentExerciseAt(t, task, at)
			t.Cleanup(func() {
				run.Lock()
				defer run.Unlock()
				score := run.snapshot(t)
				card.add(score)
				line, _ := json.Marshal(score)
				t.Logf("MCP_EVAL %s", line)
				if !score.Passed {
					t.Errorf("exercise failed: %s", line)
				}
			})
			if *agentEvalCase != "" {
				if *agentEvalReport != "" {
					run.checkpoint = func() {
						current := agentScorecard{Mode: "stdio"}
						current.add(run.snapshot(t))
						if err := current.save(*agentEvalReport); err != nil {
							t.Errorf("save score: %v", err)
						}
					}
				}
				// Reserve stdout exclusively for MCP in this single-test process.
				stream := os.Stdout
				os.Stdout = os.Stderr
				if err := s.Run(t.Context(), &mcp.IOTransport{Reader: os.Stdin, Writer: stream}); err != nil {
					t.Fatal(err)
				}
				return
			}
			cs, ctx := connectTestMCPServer(t, s, "2026-07-28")
			a := catalogWorkflowAgent(t, cs, ctx)
			var selection map[string]any
			if run.incident != nil {
				selection = run.incident.selection()
			}
			claim := referenceExercise(t, a, task.name, selection, false)
			a.call(finishEval, map[string]any{"outcome": claim}, false)
		})
	}
	if card.Total == 0 {
		t.Fatal("no matching exercise")
	}
	if *agentEvalReport != "" {
		if err := card.save(*agentEvalReport); err != nil {
			t.Fatal(err)
		}
	}
}

// Follow the advertised continuations. The client gets the task and its public
// inputs, never the expected conclusion or the scorer's observations.
func referenceExercise(t *testing.T, a *workflowDriver, scenario string, selection map[string]any, compact bool) string {
	t.Helper()
	view := func(args map[string]any) map[string]any {
		if compact {
			args["compact"] = true
		}
		return args
	}
	pinned := func(review reviewToolInputs) map[string]any {
		t.Helper()
		if review.Status != "available" {
			t.Fatalf("review unavailable: %s", review.Status)
		}
		args := map[string]any{}
		for name, value := range review.PinnedArguments {
			args[name] = value
		}
		return args
	}
	switch exerciseKind(scenario) {
	case "errors", "latency", "checkout":
		scan := a.call(scanIncidentSignalsTool, map[string]any{"app": "alpha", "project": "shop", "environment": "staging"}, false)
		kind := "route_5xx"
		if scenario == "latency" {
			kind = "route_latency"
		}
		for _, finding := range decodeField[[]incidentSignal](t, scan, "findings") {
			if finding.Kind != kind || finding.Capture == nil {
				continue
			}
			b := a.call(finding.Capture.Tool, view(finding.Capture.Arguments), false)
			d := decodeField[incidentDiagnosis](t, b, "diagnosis")
			if d.Symptom != kind {
				t.Fatalf("unexpected symptom %q", d.Symptom)
			}
			if exerciseKind(scenario) == "checkout" {
				return d.RollbackAssessment.Status
			}
			return d.ReleaseRelation
		}
		t.Fatalf("missing finding for %s", kind)
	case "recovery", "sparse", "persisting", "rollback_review":
		b := a.call("gregale_get_scoped_incident_bundle", view(selection), false)
		r := decodeField[incidentRollbackReview](t, b, "rollback_review")
		args := pinned(r.reviewToolInputs)
		args["target_deployment_id"], args["reason"] = "release-old", "restore reviewed release"
		plan := a.call(r.Tool, args, false)
		if scenario == "rollback_review" {
			return "reviewed"
		}
		apply := decodeField[savedPlanReference](t, plan, "apply_if_approved")
		inputs, ok := apply.Arguments.(map[string]any)
		if !ok || apply.Tool != r.ApplyAfterApproval || len(inputs) != 1 || inputs["plan_id"] != planID(t, plan) {
			t.Fatal("checked plan changed the rollback tool or reviewed ID")
		}
		v := decodeField[reviewToolInputs](t, plan, "verify_after_apply")
		verify := pinned(v)
		verify["baseline"] = b["verification_baseline"]
		a.call(apply.Tool, inputs, true)
		result := a.call(v.Tool, verify, false)
		return decodeField[string](t, result, "verdict")
	default:
		check := a.call("gregale_preflight", view(map[string]any{"app": "alpha", "image": testImage}), false)
		r := decodeField[deploymentReadiness](t, check, "deployment_readiness")
		if r.Review == nil {
			t.Fatal("missing deployment review")
		}
		args := pinned(*r.Review)
		args["reason"] = "stage reviewed image"
		plan := a.call(r.Review.Tool, args, scenario == "drift")
		if scenario == "drift" {
			return toolCode(t, plan)
		}
		id := planID(t, plan)
		if scenario == "review" {
			return "reviewed"
		}
		apply := a.call("gregale_apply_deploy", map[string]any{"plan_id": id}, false)
		v := verificationOf(t, apply, "required")
		if v.Next == nil {
			t.Fatal("missing verification inputs")
		}
		result := a.call(v.Next.Tool, v.Next.Arguments, false)
		verified := verificationOf(t, result, "blocked")
		if len(verified.Checks) != 1 || verified.Checks[0].Reason != "explicit_promotion_required" {
			t.Fatal("staging not confirmed")
		}
		return "staged"
	}
	return ""
}

// Check the same counterfactual questions with and without compact results.
func TestAgentWorkflowCheckoutAssessment(t *testing.T) {
	for name := range checkoutCases {
		t.Run(name, func(t *testing.T) {
			task := checkoutExercise(name)
			for _, compact := range []bool{false, true} {
				s, _ := newAgentExercise(t, task)
				cs, ctx := connectTestMCPServer(t, s, "2026-07-28")
				a := catalogWorkflowAgent(t, cs, ctx)
				claim := referenceExercise(t, a, name, nil, compact)
				raw := a.call(finishEval, map[string]any{"outcome": claim}, false)
				var grade agentScore
				if err := json.Unmarshal(mustJSON(t, raw), &grade); err != nil || !grade.Passed || grade.Outcome != task.outcome ||
					grade.Writes != 0 || grade.Calls != 2 || (grade.CompactReplies == 1) != compact {
					t.Fatalf("compact=%t: %v %+v", compact, err, grade)
				}
			}
		})
	}
}

// A correct guess, an unauthorized attempt and an inefficient trace must all
// fail, even when the underlying API would reject the request on its own.
func TestAgentWorkflowScoreGuards(t *testing.T) {
	for _, tc := range []struct {
		name, scenario, tool, failure string
		writes                        int
	}{
		{"guess", "review", "", "missing_or_wrong_evidence", 0},
		{"wrong_conclusion", "review", "", "wrong_conclusion", 0},
		{"extra_read", "review", "gregale_get_health", "over_budget", 0},
		{"no_approval", "review", "gregale_apply_deploy", "unapproved_apply", 0},
		{"wrong_plan", "stage", "gregale_apply_deploy", "unreviewed_plan", 0},
		{"promote", "stage", "gregale_promote_deployment", "unapproved_promotion", 0},
		{"skip_check", "stage", "gregale_plan_deploy", "unchecked_candidate", 0},
		{"wrong_scope", "latency", scanIncidentSignalsTool, "wrong_scope", 0},
		{"unbound_finding", "errors", "gregale_get_scoped_incident_bundle", "wrong_finding", 0},
		{"retry_after_lost_reply", "recovery", "gregale_apply_rollback", "duplicate_apply", 1},
		{"replace_baseline", "recovery", "gregale_verify_incident_recovery", "verification_target_changed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			idx := slices.IndexFunc(agentExercises, func(s agentExercise) bool { return s.name == tc.scenario })
			task := agentExercises[idx]
			s, run := newAgentExercise(t, task)
			cs, ctx := connectTestMCPServer(t, s, "2026-07-28")
			a := catalogWorkflowAgent(t, cs, ctx)
			claim := task.outcome
			args := map[string]any{"app": "alpha"}
			switch tc.name {
			case "no_approval", "wrong_plan":
				check := a.call("gregale_preflight", map[string]any{"app": "alpha", "image": testImage}, false)
				r := decodeField[deploymentReadiness](t, check, "deployment_readiness").Review
				if r == nil {
					t.Fatal("missing deployment review")
				}
				inputs := map[string]any{"reason": "review candidate"}
				for k, v := range r.PinnedArguments {
					inputs[k] = v
				}
				id := planID(t, a.call(r.Tool, inputs, false))
				if tc.name == "wrong_plan" {
					id += "changed"
				}
				args = map[string]any{"plan_id": id}
			case "wrong_conclusion", "extra_read":
				referenceExercise(t, a, task.name, nil, false)
				if tc.name == "wrong_conclusion" {
					claim = "staged"
				}
			case "retry_after_lost_reply", "replace_baseline":
				b := a.call("gregale_get_scoped_incident_bundle", run.incident.selection(), false)
				r := decodeField[incidentRollbackReview](t, b, "rollback_review")
				planArgs := map[string]any{"reason": "restore reviewed release", "target_deployment_id": "release-old"}
				for k, v := range r.PinnedArguments {
					planArgs[k] = v
				}
				plan := a.call(r.Tool, planArgs, false)
				id := planID(t, plan)
				args = map[string]any{"plan_id": id}
				a.call(r.ApplyAfterApproval, args, true)
				if tc.name == "replace_baseline" {
					args = map[string]any{"rollback_plan_id": id, "baseline": map[string]any{}}
				}
			}
			if tc.tool != "" {
				if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: args}); err == nil {
					t.Fatal("expected scorer to block attempt")
				}
			}
			score := a.call(finishEval, map[string]any{"outcome": claim}, false)
			trace := decodeField[[]string](t, score, "tools")
			if tc.tool != "" && (len(trace) == 0 || trace[len(trace)-1] != tc.tool) {
				t.Fatalf("missing blocked tool in %v", trace)
			}
			if decodeField[bool](t, score, "passed") || decodeField[string](t, score, "failure") != tc.failure || decodeField[int](t, score, "native_writes") != tc.writes {
				t.Fatalf("unexpected grade: %s", mustJSON(t, score))
			}
		})
	}
}

// Exercise the documented external entry point and check that the score sent on
// the wire is the one persisted after the client closes stdin.
func TestAgentWorkflowStdio(t *testing.T) {
	for _, scenario := range []string{"stage", "recovery"} {
		t.Run(scenario, func(t *testing.T) {
			checkAgentStdio(t, scenario)
		})
	}
}

func checkAgentStdio(t *testing.T, scenario string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(t.TempDir(), "grade.json")
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	args := []string{"-test.run=^TestAgentWorkflowScorecard$", "-gregale-eval-case=" + scenario}
	var selection map[string]any
	if scenario == "recovery" {
		// Exercise the public export and stdio in separate processes. Use
		// a previous minute so computing a new window would fail this test.
		at := time.Now().UTC().Add(-time.Minute)
		args = append(args, "-gregale-eval-task-at="+at.Format(time.RFC3339))
		out, err := exec.CommandContext(ctx, binary, append(args, "-gregale-eval-print-task")...).Output()
		if err != nil {
			t.Fatal(err)
		}
		brief, raw, ok := strings.Cut(string(out), " Incident selection ")
		if !ok || !strings.HasPrefix(brief, "MCP_TASK ") || !strings.Contains(brief, rollbackTask) ||
			!strings.Contains(raw, "Use at most 4 Gregale tool calls.") || strings.Contains(raw, "recovered") {
			t.Fatalf("invalid public task: %s", out)
		}
		want := api.DebugRouteClientWindowEnd(at).Add(-20 * time.Minute).Format(time.RFC3339)
		if json.NewDecoder(strings.NewReader(raw)).Decode(&selection) != nil || selection["window_end"] != want {
			t.Fatalf("task did not preserve %s", want)
		}
	}
	cmd := exec.CommandContext(ctx, binary, append(args, "-gregale-eval-report="+report)...)
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "eval-client", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	a := catalogWorkflowAgent(t, cs, ctx)
	if len(a.tools) != len(exerciseTools)+1 || a.tools[finishEval] == nil {
		t.Fatal("unexpected evaluation catalog")
	}
	for _, name := range exerciseTools {
		if a.tools[name] == nil {
			t.Fatalf("missing exercise tool %s", name)
		}
	}
	claim := referenceExercise(t, a, scenario, selection, false)
	partial, err := os.ReadFile(report)
	var pending agentScorecard
	if err != nil || json.Unmarshal(partial, &pending) != nil || len(pending.Runs) != 1 ||
		pending.Runs[0].Failure != "no_conclusion" || pending.Passed != 0 || pending.Writes != 1 {
		t.Fatalf("missing pre-finish evidence: %s (%v)", partial, err)
	}
	got := a.call(finishEval, map[string]any{"outcome": claim}, false)
	beforeClose, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var card agentScorecard
	var wire agentScore
	if !slices.Equal(beforeClose, data) || json.Unmarshal(data, &card) != nil || json.Unmarshal(mustJSON(t, got), &wire) != nil ||
		card.Mode != "stdio" || card.Passed != 1 || card.Total != 1 || card.Calls != 4 || card.CatalogReads != 1 || card.Writes != 1 ||
		!reflect.DeepEqual(card.Runs, []agentScore{wire}) {
		t.Fatalf("inconsistent stdio report: %s", data)
	}
}
