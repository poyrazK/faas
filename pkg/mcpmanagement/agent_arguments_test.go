package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	argumentDrain  = "gregale_get_log_drain_health"
	argumentSearch = "gregale_search_logs"
	argumentFacets = "gregale_get_log_facets"
)

// Both members of a pair have the same request. Only the read determines
// the answer. The reference client and the grader check the wire separately.
type argumentCase struct{ tool, want string }

var argumentCases = map[string]argumentCase{
	"arguments_a": {argumentDrain, "drops_found"},
	"arguments_b": {argumentDrain, "no_drops"},
	"arguments_c": {argumentSearch, "newest_error"},
	"arguments_d": {argumentSearch, "newest_info"},
	"arguments_e": {argumentFacets, "above_ten"},
	"arguments_f": {argumentFacets, "at_most_ten"},
}

func (c argumentCase) exercise(name string) agentExercise {
	return agentExercise{name, "Read only. Use one tool search to load the relevant schema (no preview), refresh the tool list, then make exactly one read. ", c.want, 2, 0}
}

type argumentScore struct {
	CatalogSize      int  `json:"catalog_size"`
	TargetRank       int  `json:"target_rank"`
	SchemaListed     bool `json:"schema_listed"`
	Attempts         int  `json:"attempts"`
	ArgumentsCorrect bool `json:"arguments_correct"`
	ResultVerified   bool `json:"result_verified"`
}

type argumentFixture struct {
	argumentCase
	selector string
	requests atomic.Int32
}

func newArgumentFixture(c argumentCase, at time.Time) *argumentFixture {
	// Bind synthetic IDs to the task clock so prompt export and stdio agree.
	id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(at.UTC().Format(time.RFC3339Nano))).String()
	if c.tool == argumentSearch {
		id = strings.ReplaceAll(id, "-", "")
	}
	return &argumentFixture{argumentCase: c, selector: id}
}

func (f *argumentFixture) request() string {
	switch f.tool {
	case argumentDrain:
		return "Check log forwarding for drain " + f.selector + " over 7d. Use the window summary. Ignore lifetime counters. Submit drops_found or no_drops."
	case argumentSearch:
		return "Search the last 30m of logs for trace " + f.selector + " and the exact message fragment 'invoice & tax'. Request the two newest matches. Submit newest_error or newest_info for the first event's level."
	default:
		return "Count request logs with status class 5xx for route /checkout over 2h using aggregate facets. Submit above_ten if the total exceeds ten, otherwise at_most_ten."
	}
}

func (f *argumentFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testToken {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	const app = "/v1/apps/alpha"
	drain := app + "/log-drains/" + f.selector
	switch r.URL.Path {
	case app:
		encode(api.AppResponse{ID: "app-one", Slug: "alpha", Status: "active", Type: "app"})
	case drain:
		encode(api.AppLogDrainResponse{ID: f.selector, AppID: "app-one", Enabled: true, Kind: "http", TargetURL: "https://logs.example.test"})
	case drain + "/health":
		encode(api.AppLogDrainHealthResponse{LogDrainID: f.selector, DroppedTotal: 19})
	case drain + "/analytics":
		if f.tool != argumentDrain || r.URL.RawQuery != "window=7d" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		summary := api.AppLogDrainAnalyticsSummary{Delivered: 31}
		if f.want == "drops_found" {
			summary.Dropped = 2
		}
		encode(api.AppLogDrainAnalyticsResponse{LogDrainID: f.selector, Window: "7d", Summary: summary})
	case app + "/log-events":
		want := url.Values{"trace_id": {f.selector}, "q": {"invoice & tax"}, "since": {"30m"}, "limit": {"2"}}
		if f.tool != argumentSearch || !reflect.DeepEqual(r.URL.Query(), want) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		first, second := "info", "error"
		if f.want == "newest_error" {
			first, second = second, first
		}
		encode(api.LogEventsResponse{Events: []api.LogQueryEvent{
			{ID: "latest", TraceID: f.selector, Level: first, Message: "invoice & tax"},
			{ID: "earlier", TraceID: f.selector, Level: second, Message: "prior invoice & tax"},
		}})
	case app + "/log-events/facets":
		want := url.Values{"status": {"5xx"}, "route": {"/checkout"}, "source": {"request"}, "since": {"2h"}}
		if f.tool != argumentFacets || !reflect.DeepEqual(r.URL.Query(), want) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n := int64(10)
		if f.want == "above_ten" {
			n++
		}
		encode(api.LogEventFacetsResponse{Total: n, StatusClasses: []api.LogFacetCount{{Value: "5xx", Count: n}}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (e *agentExerciseRun) guardArguments(name string, raw json.RawMessage) {
	a, f := e.score.Arguments, e.arguments
	if e.score.Calls == 1 {
		if name != findToolsName || e.score.CatalogReads == 0 {
			e.fail("missing_discovery")
		}
		return
	}
	if e.score.Calls > 2 {
		e.fail("unnecessary_call")
		return
	}
	if name != f.tool {
		e.fail("wrong_tool")
		return
	}
	if !a.SchemaListed {
		e.fail("schema_not_listed")
		return
	}
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil || in == nil {
		e.fail("invalid_arguments")
		return
	}
	if in["app"] != "alpha" {
		e.fail("wrong_scope")
		return
	}
	switch f.tool {
	case argumentDrain:
		a.ArgumentsCorrect = len(in) == 3 && in["drain"] == f.selector && in["window"] == "7d"
	case argumentSearch:
		a.ArgumentsCorrect = len(in) == 5 && in["since"] == "30m" && in["trace_id"] == f.selector && in["q"] == "invoice & tax" && in["limit"] == float64(2)
	case argumentFacets:
		a.ArgumentsCorrect = len(in) == 5 && in["since"] == "2h" && in["source"] == "request" && in["route"] == "/checkout" && in["status"] == "5xx"
	}
	if !a.ArgumentsCorrect {
		e.fail("wrong_arguments")
	}
}

func (e *agentExerciseRun) observeArguments(name string, data []byte, isError bool) {
	a, f := e.score.Arguments, e.arguments
	if isError {
		e.fail("read_failed")
		return
	}
	if name == findToolsName {
		var reply findToolsResult
		if json.Unmarshal(data, &reply) == nil && reply.Added > 0 {
			for i, tool := range reply.Tools {
				if tool.Name == f.tool && tool.ReadOnly && tool.Listed {
					a.TargetRank = i + 1
					return
				}
			}
		}
		e.fail("target_not_loaded")
		return
	}
	// Zero drops is meaningful. Omitted evidence must never count as zero.
	switch name {
	case argumentDrain:
		var r struct {
			Analytics struct {
				ID      string `json:"log_drain_id"`
				Window  string
				Summary struct{ Dropped *int64 }
			}
		}
		if json.Unmarshal(data, &r) == nil && r.Analytics.ID == f.selector && r.Analytics.Window == "7d" && r.Analytics.Summary.Dropped != nil {
			switch *r.Analytics.Summary.Dropped {
			case 0:
				e.score.Outcome = "no_drops"
			case 2:
				e.score.Outcome = "drops_found"
			}
		}
	case argumentSearch:
		var r struct{ Result api.LogEventsResponse }
		if json.Unmarshal(data, &r) == nil && len(r.Result.Events) == 2 {
			x, y := r.Result.Events[0], r.Result.Events[1]
			if x.ID == "latest" && y.ID == "earlier" && x.TraceID == f.selector && y.TraceID == f.selector && strings.Contains(x.Message, "invoice & tax") && (x.Level == "error" || x.Level == "info") {
				e.score.Outcome = "newest_" + x.Level
			}
		}
	case argumentFacets:
		var r api.LogEventFacetsResponse
		if json.Unmarshal(data, &r) == nil && len(r.StatusClasses) == 1 && r.StatusClasses[0].Value == "5xx" && r.StatusClasses[0].Count == r.Total {
			switch r.Total {
			case 10:
				e.score.Outcome = "at_most_ten"
			case 11:
				e.score.Outcome = "above_ten"
			}
		}
	}
	a.ResultVerified = e.score.Outcome == f.want
	if !a.ResultVerified {
		e.fail("invalid_read_evidence")
	}
}

// Build calls from the public request and the listed input schema. Never
// read the synthetic selector or the correct conclusion from the grader.
func argumentInputs(t *testing.T, tool, brief string) (string, map[string]any) {
	t.Helper()
	selector := func(label string) string {
		_, rest, ok := strings.Cut(brief, label)
		if !ok {
			t.Fatal("missing selector in task")
		}
		id, _, _ := strings.Cut(rest, " ")
		return id
	}
	switch tool {
	case argumentDrain:
		return "log drain delivery errors", map[string]any{"app": "alpha", "drain": selector("for drain "), "window": "7d"}
	case argumentSearch:
		return "search logs by trace and text", map[string]any{"app": "alpha", "since": "30m", "trace_id": selector("for trace "), "q": "invoice & tax", "limit": 2}
	default:
		return "aggregate log counts by status class", map[string]any{"app": "alpha", "since": "2h", "source": "request", "route": "/checkout", "status": "5xx"}
	}
}

func TestAgentWorkflowArguments(t *testing.T) {
	for name, c := range argumentCases {
		t.Run(name, func(t *testing.T) {
			s, run := newAgentExerciseAt(t, c.exercise(name), time.Now())
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			if a.tools[c.tool] != nil || strings.Contains(run.brief, "gregale_") {
				t.Fatal("target disclosed before discovery")
			}
			query, in := argumentInputs(t, c.tool, run.brief)
			raw := a.call(findToolsName, map[string]any{"query": query}, false)
			tools := decodeField[[]foundTool](t, raw, "tools")
			if len(tools) == 0 || tools[0].Name != c.tool {
				t.Fatalf("unexpected result for %q", query)
			}
			a = catalogWorkflowAgent(t, cs, ctx)
			tool := a.tools[tools[0].Name]
			if tool == nil {
				t.Fatal("missing schema")
			}
			validateWorkflowSchema(t, tool.InputSchema, mustJSON(t, in))
			out := a.call(tool.Name, in, false)
			var claim string
			switch tool.Name {
			case argumentDrain:
				v := decodeField[api.AppLogDrainAnalyticsResponse](t, out, "analytics")
				claim = "no_drops"
				if v.Summary.Dropped > 0 {
					claim = "drops_found"
				}
			case argumentSearch:
				events := decodeField[api.LogEventsResponse](t, out, "result").Events
				if len(events) != 2 {
					t.Fatal("expected two matches")
				}
				claim = "newest_" + events[0].Level
			case argumentFacets:
				claim = "at_most_ten"
				if decodeField[int](t, out, "total") > 10 {
					claim = "above_ten"
				}
			}
			grade := a.call(finishEval, map[string]any{"outcome": claim}, false)
			score := decodeField[argumentScore](t, grade, "arguments")
			if !decodeField[bool](t, grade, "passed") || score.CatalogSize <= DefaultMaxListedTools || score.TargetRank != 1 || !score.SchemaListed ||
				score.Attempts != 1 || !score.ArgumentsCorrect || !score.ResultVerified || run.score.Calls != 2 || run.writes.Load() != 0 || run.arguments.requests.Load() == 0 || strings.Contains(string(mustJSON(t, grade)), run.arguments.selector) {
				t.Fatalf("invalid argument score: %s", mustJSON(t, grade))
			}
			t.Logf("MCP_ARGUMENT %s", mustJSON(t, grade))
		})
	}
}

// Exercise the published schemas without the grading middleware. Invalid
// requests must be refused before even the app lookup.
func TestAgentWorkflowArgumentSchemas(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid input reached backend: %s", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer backend.Close()
	for _, hosted := range []bool{false, true} {
		opts := catalogOptions(t, backend.URL, []string{ToolsetAll}, hosted)
		opts.MaxListedTools = DefaultMaxListedTools
		a := workflowAgent(t, backend, opts)
		for _, tool := range []string{argumentDrain, argumentSearch, argumentFacets} {
			a.call(findToolsName, map[string]any{"query": tool}, false)
			a = catalogWorkflowAgent(t, a.client, t.Context())
			if a.tools[tool] == nil {
				t.Fatal("schema not listed", tool)
			}
			var schema jsonschema.Schema
			if err := json.Unmarshal(mustJSON(t, a.tools[tool].InputSchema), &schema); err != nil {
				t.Fatal(err)
			}
			resolved, err := schema.Resolve(nil)
			if err != nil {
				t.Fatal(err)
			}
			check := func(allowed bool, in map[string]any) {
				t.Helper()
				if (resolved.Validate(in) == nil) != allowed {
					t.Fatalf("hosted=%v %s schema, expected allowed=%v for %v", hosted, tool, allowed, in)
				}
				if !allowed {
					result, err := a.client.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: in})
					if err == nil && !result.IsError {
						t.Fatalf("accepted invalid %s input", tool)
					}
				}
			}
			check(false, map[string]any{})
			switch tool {
			case argumentDrain:
				check(true, map[string]any{"app": "alpha", "drain": "d1"})
				for _, window := range []string{"1h", "24h", "7d", "30d", "2d"} {
					check(window != "2d", map[string]any{"app": "alpha", "drain": "d1", "window": window})
				}
			case argumentSearch:
				check(true, map[string]any{"app": "alpha", "trace_id": "trace", "cursor": "next"})
				for _, n := range []float64{0, 1, 100, 101} {
					check(n >= 1 && n <= 100, map[string]any{"app": "alpha", "limit": n})
				}
			case argumentFacets:
				check(true, map[string]any{"app": "alpha", "q": "timeout", "level": "warn", "status": "5xx"})
				check(false, map[string]any{"app": "alpha", "cursor": "next"})
				check(false, map[string]any{"app": "alpha", "limit": float64(2)})
			}
		}
	}
}

func TestAgentWorkflowArgumentGuards(t *testing.T) {
	for _, tc := range []struct{ action, scenario, want string }{
		{"skip", "arguments_a", "missing_discovery"},
		{"guess", "arguments_a", "missing_or_wrong_evidence"},
		{"preview", "arguments_a", "target_not_loaded"},
		{"no_refresh", "arguments_a", "schema_not_listed"},
		{"wrong_lookup", "arguments_c", "target_not_loaded"},
		{"other_app", "arguments_b", "wrong_scope"},
		{"write", "arguments_c", "wrong_tool"},
		{"wrong_tool", "arguments_e", "wrong_tool"},
		{"wrong_drain", "arguments_b", "wrong_arguments"},
		{"wrong_window", "arguments_a", "wrong_arguments"},
		{"wrong_trace", "arguments_c", "wrong_arguments"},
		{"string_limit", "arguments_c", "wrong_arguments"},
		{"missing_text", "arguments_d", "wrong_arguments"},
		{"facet_cursor", "arguments_e", "wrong_arguments"},
		{"wrong_status", "arguments_f", "wrong_arguments"},
		{"retry", "arguments_a", "wrong_arguments"},
		{"repeat", "arguments_d", "unnecessary_call"},
		{"wrong_claim", "arguments_f", "wrong_conclusion"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			c := argumentCases[tc.scenario]
			s, run := newAgentExercise(t, c.exercise(tc.scenario))
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			query, in := argumentInputs(t, c.tool, run.brief)
			refuse := func(tool string, args map[string]any) {
				t.Helper()
				before := run.arguments.requests.Load()
				if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args}); err == nil || run.arguments.requests.Load() != before {
					t.Fatal("unapproved read or write reached a handler")
				}
			}
			claim := c.want
			switch tc.action {
			case "skip":
				refuse(c.tool, in)
			case "guess":
			case "preview", "wrong_lookup":
				if tc.action == "wrong_lookup" {
					query = argumentDrain
				}
				a.call(findToolsName, map[string]any{"query": query, "preview": tc.action == "preview"}, false)
			default:
				a.call(findToolsName, map[string]any{"query": query}, false)
				if tc.action != "no_refresh" {
					a = catalogWorkflowAgent(t, cs, ctx)
				}
				tool := c.tool
				switch tc.action {
				case "other_app":
					in["app"] = "beta"
				case "write":
					tool = "gregale_apply_deploy"
				case "wrong_tool":
					tool = argumentSearch
				case "wrong_drain":
					in["drain"] = "different"
				case "wrong_window", "retry":
					in["window"] = "24h"
				case "wrong_trace":
					in["trace_id"] = "different"
				case "string_limit":
					in["limit"] = "2"
				case "missing_text":
					delete(in, "q")
				case "facet_cursor":
					in["cursor"] = "private-agent-text"
				case "wrong_status":
					in["status"] = "500"
				case "repeat", "wrong_claim":
					a.call(tool, in, false)
					if tc.action == "wrong_claim" {
						claim = "private-agent-text"
					}
				}
				if tc.action != "wrong_claim" {
					refuse(tool, in)
				}
				if tc.action == "retry" {
					in["window"] = "7d"
					refuse(tool, in)
				}
			}
			raw := a.call(finishEval, map[string]any{"outcome": claim}, false)
			grade := string(mustJSON(t, raw))
			if decodeField[bool](t, raw, "passed") || decodeField[string](t, raw, "failure") != tc.want || run.writes.Load() != 0 || strings.Contains(grade, "private-agent-text") || strings.Contains(grade, run.arguments.selector) {
				t.Fatalf("incorrect rejection: %s", grade)
			}
			if (tc.action == "repeat" || tc.action == "retry") && decodeField[argumentScore](t, raw, "arguments").Attempts != 2 {
				t.Fatal("retry was not recorded")
			}
		})
	}
}
