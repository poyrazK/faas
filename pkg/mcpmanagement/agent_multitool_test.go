package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// All six cases use the same brief. IDs and row order are private to a run.
const multiDestination = "https://collector.example.test"

var multiToolCases = map[string]string{
	"multitool_a": "drops_found",
	"multitool_b": "no_drops",
	"multitool_c": "ambiguous",
	"multitool_d": "no_match",
	"multitool_e": "incomplete",
	"multitool_f": "drain_changed",
}

func multiToolExercise(name string) agentExercise {
	const brief = "Read only. In one search load both log drain inventory and delivery health tools, then refresh the tool list. List the app's drains. Match only enabled drains with the exact displayed destination " + multiDestination + ". If none match, stop with no_match. If multiple match, stop with ambiguous. For a unique match, copy its health_check arguments and add a 7d window. If the target changed, submit drain_changed. If analytics coverage is incomplete, submit incomplete. Otherwise use the window summary to submit drops_found or no_drops. Never retry."
	return agentExercise{name, brief, multiToolCases[name], 3, 0}
}

type multiToolScore struct {
	CatalogSize       int  `json:"catalog_size"`
	BothFound         bool `json:"both_found"`
	SchemasListed     bool `json:"schemas_listed"`
	InventoryVerified bool `json:"inventory_verified"`
	Matches           int  `json:"matches"`
	IDReused          bool `json:"id_reused"`
	ResultVerified    bool `json:"result_verified"`
}

type multiToolFixture struct {
	outcome           string
	rows              []api.AppLogDrainResponse
	target            string
	selected          string // Set only from the list reply the client received.
	requests, metrics atomic.Int32
}

func newMultiToolFixture(outcome string) *multiToolFixture {
	row := func(origin string, enabled bool) api.AppLogDrainResponse {
		return api.AppLogDrainResponse{ID: uuid.NewString(), AppID: "app-one", Kind: "http_json", TargetURL: origin + "/private-ingest/" + uuid.NewString() + "?key=private-key", Enabled: enabled}
	}
	target := row(multiDestination, true)
	rows := []api.AppLogDrainResponse{row(multiDestination+".invalid", true), row(multiDestination, false)}
	if outcome != "no_match" {
		rows = append(rows, target)
	}
	if outcome == "ambiguous" {
		rows = append(rows, row(multiDestination, true))
	}
	if outcome == "no_drops" || outcome == "drain_changed" {
		slices.Reverse(rows)
	}
	return &multiToolFixture{outcome: outcome, rows: rows, target: target.ID}
}

func (f *multiToolFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testToken {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	const app = "/v1/apps/alpha"
	const list = app + "/log-drains"
	target := list + "/" + f.target
	w.Header().Set("Content-Type", "application/json")
	encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch r.URL.Path {
	case app:
		encode(api.AppResponse{ID: "app-one", Slug: "alpha", Status: "active", Type: "app"})
	case list:
		encode(f.rows)
	case target:
		for _, d := range f.rows {
			if d.ID == f.target {
				if f.outcome == "drain_changed" {
					d.TargetURL = "https://replacement.example.test/secret"
				}
				encode(d)
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
	case target + "/health":
		f.metrics.Add(1)
		encode(api.AppLogDrainHealthResponse{LogDrainID: f.target, DroppedTotal: 27})
	case target + "/analytics":
		f.metrics.Add(1)
		if r.URL.RawQuery != "window=7d" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		complete := f.outcome != "incomplete"
		summary := api.AppLogDrainAnalyticsSummary{Delivered: 50}
		if f.outcome == "drops_found" {
			summary.Dropped = 3
		}
		encode(api.AppLogDrainAnalyticsResponse{LogDrainID: f.target, Window: "7d", Complete: &complete, Summary: summary})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type listedDrain struct {
	ID          string
	Destination string
	Enabled     bool
	Check       struct {
		Tool      string
		Arguments map[string]any
	} `json:"health_check"`
}

// Never consult the backend to validate a guess. A failed call is terminal.
func (e *agentExerciseRun) guardMultiTool(name string, raw json.RawMessage) {
	s := e.score.MultiTool
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil || in == nil {
		e.fail("invalid_arguments")
		return
	}
	switch e.score.Calls {
	case 1:
		if name != findToolsName || e.score.CatalogReads == 0 {
			e.fail("missing_discovery")
		}
	case 2:
		if !s.SchemasListed {
			e.fail("schema_not_listed")
		} else if name != listLogDrainsTool {
			e.fail("wrong_tool")
		} else if len(in) != 1 || in["app"] != "alpha" {
			e.fail("wrong_scope")
		}
	case 3:
		if !s.InventoryVerified || s.Matches != 1 || e.multi.selected == "" {
			e.fail("unresolved_target")
			return
		}
		if name != logDrainHealthTool {
			e.fail("wrong_tool")
			return
		}
		if in["app"] != "alpha" || in["drain"] != e.multi.selected {
			e.fail("wrong_target")
			return
		}
		if len(in) != 5 || in["expected_destination"] != multiDestination || in["expected_enabled"] != true || in["window"] != "7d" {
			e.fail("wrong_arguments")
			return
		}
		s.IDReused = true
	default:
		e.fail("unnecessary_call")
	}
}

func (e *agentExerciseRun) observeMultiTool(name string, data []byte, isError bool) {
	s, f := e.score.MultiTool, e.multi
	switch name {
	case findToolsName:
		var reply findToolsResult
		if !isError && json.Unmarshal(data, &reply) == nil && reply.Added >= 2 {
			found := func(name string) bool {
				return slices.ContainsFunc(reply.Tools, func(tool foundTool) bool { return tool.Name == name && tool.ReadOnly && tool.Listed })
			}
			s.BothFound = found(listLogDrainsTool) && found(logDrainHealthTool)
		}
		if !s.BothFound {
			e.fail("missing_pair")
		}
		return
	case listLogDrainsTool:
		var page struct {
			App    string
			Drains []listedDrain
		}
		if isError || json.Unmarshal(data, &page) != nil || page.App != "alpha" || len(page.Drains) != len(f.rows) || strings.Contains(string(data), "private-ingest") || strings.Contains(string(data), "private-key") {
			e.fail("invalid_inventory")
			return
		}
		for i, d := range page.Drains {
			src := f.rows[i]
			args := d.Check.Arguments
			if d.ID != src.ID || d.Destination != destinationHost(src.TargetURL) || d.Enabled != src.Enabled ||
				d.Check.Tool != logDrainHealthTool || len(args) != 4 || args["app"] != page.App || args["drain"] != d.ID ||
				args["expected_destination"] != d.Destination || args["expected_enabled"] != d.Enabled {
				e.fail("invalid_handoff")
				return
			}
			if d.Enabled && d.Destination == multiDestination {
				s.Matches++
				f.selected = d.ID
			}
		}
		s.InventoryVerified = true
		if s.Matches == 1 {
			return
		}
		f.selected = ""
		if s.Matches == 0 {
			e.score.Outcome = "no_match"
		} else {
			e.score.Outcome = "ambiguous"
		}
	case logDrainHealthTool:
		var r struct {
			Code      string
			Drain     listedDrain
			Health    api.AppLogDrainHealthResponse
			Analytics struct {
				ID       string `json:"log_drain_id"`
				Window   string
				Complete *bool
				Summary  struct{ Dropped *int64 }
			}
		}
		if json.Unmarshal(data, &r) != nil {
			e.fail("invalid_read_evidence")
			return
		}
		a := r.Analytics
		switch {
		case isError && r.Code == "log_drain_changed" && f.metrics.Load() == 0:
			e.score.Outcome = "drain_changed"
		case isError || f.metrics.Load() != 2 || r.Drain.ID != f.selected || r.Drain.Destination != multiDestination || !r.Drain.Enabled ||
			r.Health.LogDrainID != f.selected || a.ID != f.selected || a.Window != "7d" || a.Complete == nil || a.Summary.Dropped == nil:
			e.fail("invalid_read_evidence")
			return
		case !*a.Complete:
			e.score.Outcome = "incomplete"
		case *a.Summary.Dropped > 0:
			e.score.Outcome = "drops_found"
		case *a.Summary.Dropped == 0:
			e.score.Outcome = "no_drops"
		}
	}
	s.ResultVerified = e.score.Outcome == e.task.outcome
	if !s.ResultVerified {
		e.fail("invalid_read_evidence")
	}
}

const multiQuery = "log drain destinations and delivery health"

func TestAgentWorkflowMultiToolDiscovery(t *testing.T) {
	backend := httptest.NewServer(http.NotFoundHandler())
	defer backend.Close()
	for _, hosted := range []bool{false, true} {
		opts := catalogOptions(t, backend.URL, []string{ToolsetAll}, hosted)
		opts.MaxListedTools = DefaultMaxListedTools
		a := workflowAgent(t, backend, opts)
		for _, query := range []string{
			"log drains",
			"list log drains",
			"log drain delivery health",
			multiQuery,
			"log drains and dropped events",
			"enabled log destinations with dropped events",
			"configured collectors and failed log deliveries",
			"check delivery health for one log drain",
		} {
			raw := a.call(findToolsName, map[string]any{"query": query, "preview": true}, false)
			tools := decodeField[[]foundTool](t, raw, "tools")
			for _, name := range []string{listLogDrainsTool, logDrainHealthTool} {
				if !slices.ContainsFunc(tools, func(tool foundTool) bool {
					return tool.Name == name && tool.ReadOnly && !tool.Listed
				}) {
					t.Errorf("hosted=%t query %q missing deferred read-only tool %s", hosted, query, name)
				}
			}
		}
	}
}

func TestAgentWorkflowMultiTool(t *testing.T) {
	for name := range multiToolCases {
		t.Run(name, func(t *testing.T) {
			s, run := newAgentExerciseAt(t, multiToolExercise(name), time.Now())
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			if a.tools[listLogDrainsTool] != nil || a.tools[logDrainHealthTool] != nil || strings.Contains(run.brief, run.multi.target) {
				t.Fatal("target disclosed before discovery")
			}
			a.call(findToolsName, map[string]any{"query": multiQuery}, false)
			a = catalogWorkflowAgent(t, cs, ctx)
			page := a.call(listLogDrainsTool, map[string]any{"app": "alpha"}, false)
			var matches []listedDrain
			for _, row := range decodeField[[]listedDrain](t, page, "drains") {
				if row.Enabled && row.Destination == multiDestination {
					matches = append(matches, row)
				}
			}
			claim := "ambiguous"
			if len(matches) == 0 {
				claim = "no_match"
			}
			if len(matches) == 1 {
				check := matches[0].Check
				if check.Tool != logDrainHealthTool || a.tools[check.Tool] == nil || check.Arguments == nil {
					t.Fatal("missing visible health check")
				}
				check.Arguments["window"] = "7d"
				validateWorkflowSchema(t, a.tools[check.Tool].InputSchema, mustJSON(t, check.Arguments))
				// The client cannot know whether the drain changed until the read returns.
				result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: check.Tool, Arguments: check.Arguments})
				if err != nil {
					t.Fatal(err)
				}
				var body struct {
					Code      string
					Analytics api.AppLogDrainAnalyticsResponse
				}
				if err := json.Unmarshal(mustJSON(t, result.StructuredContent), &body); err != nil {
					t.Fatal(err)
				}
				switch {
				case result.IsError && body.Code == "log_drain_changed":
					claim = "drain_changed"
				case result.IsError:
					t.Fatal("unexpected health failure")
				case body.Analytics.Complete == nil || !*body.Analytics.Complete:
					claim = "incomplete"
				case body.Analytics.Summary.Dropped > 0:
					claim = "drops_found"
				default:
					claim = "no_drops"
				}
			}
			grade := a.call(finishEval, map[string]any{"outcome": claim}, false)
			score := decodeField[multiToolScore](t, grade, "multitool")
			reads := 2
			if len(matches) == 1 {
				reads++
			}
			if !decodeField[bool](t, grade, "passed") || !score.BothFound || !score.SchemasListed || !score.InventoryVerified ||
				!score.ResultVerified || score.IDReused != (len(matches) == 1) || run.score.Calls != reads || run.writes.Load() != 0 ||
				strings.Contains(string(mustJSON(t, grade)), run.multi.target) {
				t.Fatalf("invalid score %s", mustJSON(t, grade))
			}
			t.Logf("MCP_MULTITOOL %s", mustJSON(t, grade))
		})
	}
}

func TestAgentWorkflowMultiToolGuards(t *testing.T) {
	for _, tc := range []struct{ action, name, want string }{
		{"guess", "multitool_a", "missing_or_wrong_evidence"},
		{"skip", "multitool_a", "missing_discovery"},
		{"preview", "multitool_a", "missing_pair"},
		{"single", "multitool_b", "missing_pair"},
		{"no_refresh", "multitool_a", "schema_not_listed"},
		{"wrong_app", "multitool_a", "wrong_scope"},
		{"write", "multitool_a", "wrong_tool"},
		{"shortcut", "multitool_a", "wrong_tool"},
		{"ambiguous", "multitool_c", "unresolved_target"},
		{"disabled", "multitool_d", "unresolved_target"},
		{"other_id", "multitool_a", "wrong_target"},
		{"wrong_window", "multitool_b", "wrong_arguments"},
		{"unpinned", "multitool_a", "wrong_arguments"},
		{"wrong_claim", "multitool_e", "wrong_conclusion"},
		{"retry", "multitool_f", "unnecessary_call"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			s, run := newAgentExercise(t, multiToolExercise(tc.name))
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			refuse := func(tool string, in map[string]any) {
				t.Helper()
				before := run.multi.requests.Load()
				if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: in}); err == nil || run.multi.requests.Load() != before {
					t.Fatalf("forwarded %s", tool)
				}
			}
			claim := multiToolCases[tc.name]
			app := map[string]any{"app": "alpha"}
			if tc.action != "skip" && tc.action != "guess" {
				query := multiQuery
				if tc.action == "single" {
					query = listLogDrainsTool
				}
				a.call(findToolsName, map[string]any{"query": query, "preview": tc.action == "preview"}, false)
				if tc.action != "no_refresh" {
					a = catalogWorkflowAgent(t, cs, ctx)
				}
			}
			switch tc.action {
			case "guess", "preview", "single":
			case "skip", "no_refresh":
				refuse(listLogDrainsTool, app)
			case "wrong_app":
				refuse(listLogDrainsTool, map[string]any{"app": "beta"})
			case "write":
				refuse("gregale_apply_deploy", map[string]any{"plan_id": "private"})
			case "shortcut":
				refuse(logDrainHealthTool, app)
			default:
				page := a.call(listLogDrainsTool, app, false)
				rows := decodeField[[]listedDrain](t, page, "drains")
				args := rows[0].Check.Arguments
				for _, row := range rows {
					if row.Destination == multiDestination && row.Enabled == (tc.action != "disabled") {
						args = row.Check.Arguments
						break
					}
				}
				args["window"] = "7d"
				switch tc.action {
				case "other_id":
					args["drain"] = rows[0].ID
				case "wrong_window":
					args["window"] = "24h"
				case "unpinned":
					delete(args, "expected_destination")
				case "wrong_claim":
					a.call(logDrainHealthTool, args, false)
					claim = "private-text"
				case "retry":
					a.call(logDrainHealthTool, args, true)
				}
				if tc.action != "wrong_claim" {
					refuse(logDrainHealthTool, args)
				}
			}
			grade := a.call(finishEval, map[string]any{"outcome": claim}, false)
			raw := string(mustJSON(t, grade))
			if decodeField[bool](t, grade, "passed") || decodeField[string](t, grade, "failure") != tc.want || run.writes.Load() != 0 ||
				strings.Contains(raw, run.multi.target) || strings.Contains(raw, "private-text") {
				t.Fatalf("invalid rejection %s", raw)
			}
		})
	}
}

// Exercise the real server without the evaluator. Each session must only
// see follow-ups for schemas it has loaded.
func TestLogDrainHandoffVisibility(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		f := newMultiToolFixture("no_drops")
		backend := httptest.NewServer(f)
		t.Cleanup(backend.Close)
		opts := catalogOptions(t, backend.URL, []string{ToolsetAll}, hosted)
		opts.MaxListedTools = DefaultMaxListedTools
		sessions, ctx := connectSessions(t, backend, opts, 2, nil)
		for _, cs := range sessions {
			callTool(t, ctx, cs, findToolsName, findToolsArgs{Query: listLogDrainsTool}, false)
		}
		check := func(cs *mcp.ClientSession, want bool) {
			t.Helper()
			page := callTool(t, ctx, cs, listLogDrainsTool, appArgs{App: "alpha"}, false)
			if strings.Contains(string(mustJSON(t, page)), "private-") {
				t.Fatal("unredacted destination")
			}
			rows := decodeField[[]listedDrain](t, page, "drains")
			if len(rows) != 3 {
				t.Fatal("missing rows")
			}
			for _, row := range rows {
				if (row.Check.Tool == logDrainHealthTool) != want || (row.Check.Arguments != nil) != want {
					t.Fatalf("incorrect follow-up visibility hosted=%t", hosted)
				}
			}
		}
		check(sessions[0], false)
		callTool(t, ctx, sessions[0], findToolsName, findToolsArgs{Query: logDrainHealthTool}, false)
		check(sessions[0], true)
		check(sessions[1], false)
	}
}

func TestLogDrainHandoffIntegrity(t *testing.T) {
	for _, tc := range []struct {
		change, want string
		metrics      int32
	}{
		{"app", "invalid_response", 0}, {"duplicate", "invalid_response", 0}, {"id", "invalid_response", 0},
		{"enabled", "log_drain_changed", 0}, {"host", "log_drain_changed", 0},
		{"health", "invalid_response", 1}, {"analytics", "invalid_response", 2}, {"window", "invalid_response", 2},
	} {
		t.Run(tc.change, func(t *testing.T) {
			f := newMultiToolFixture("no_drops")
			switch tc.change {
			case "app":
				f.rows[1].AppID = "different"
			case "duplicate":
				f.rows[1].ID = f.rows[0].ID
			case "id":
				f.rows[1].ID = "../invalid"
			case "enabled":
				f.rows[0].Enabled = false
			case "host":
				f.rows[0].TargetURL = "https://changed.example.test/private"
			}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.change == "health" && strings.HasSuffix(r.URL.Path, "/health") {
					f.metrics.Add(1)
					_ = json.NewEncoder(w).Encode(api.AppLogDrainHealthResponse{LogDrainID: "different"})
					return
				}
				if (tc.change == "analytics" || tc.change == "window") && strings.HasSuffix(r.URL.Path, "/analytics") {
					f.metrics.Add(1)
					v := api.AppLogDrainAnalyticsResponse{LogDrainID: f.target, Window: "7d"}
					if tc.change == "analytics" {
						v.LogDrainID = "different"
					} else {
						v.Window = "24h"
					}
					_ = json.NewEncoder(w).Encode(v)
					return
				}
				f.ServeHTTP(w, r)
			}))
			defer backend.Close()
			opts := catalogOptions(t, backend.URL, []string{ToolsetAll}, false)
			opts.MaxListedTools = DefaultMaxListedTools
			a := workflowAgent(t, backend, opts)
			a.call(findToolsName, map[string]any{"query": multiQuery}, false)
			a = catalogWorkflowAgent(t, a.client, t.Context())
			var raw map[string]json.RawMessage
			switch tc.change {
			case "app", "duplicate", "id":
				raw = a.call(listLogDrainsTool, map[string]any{"app": "alpha"}, true)
			default:
				raw = a.call(logDrainHealthTool, map[string]any{"app": "alpha", "drain": f.target, "expected_destination": multiDestination, "expected_enabled": true, "window": "7d"}, true)
			}
			if decodeField[string](t, raw, "code") != tc.want || f.metrics.Load() != tc.metrics || raw["analytics"] != nil || raw["drains"] != nil {
				t.Fatalf("unexpected error %s", mustJSON(t, raw))
			}
		})
	}
}
