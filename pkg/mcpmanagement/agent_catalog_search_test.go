package mcpmanagement

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Keep the brief independent of the client's query and the grader's key.
// Cases a-f form the original selection benchmark. Precision also runs g-j.
type discoveryTask struct{ request, target string }

var discoveryCases = map[string]discoveryTask{
	"discovery_a": {"A colleague never received their invite. I need the organization's current members, their roles and pending invitations in one view.", "gregale_list_org_members"},
	"discovery_b": {"Our external log collector has gone quiet. I need the delivered and dropped counts plus the latest delivery error for a particular drain.", "gregale_get_log_drain_health"},
	"discovery_c": {"Finance wants to know how much of last month's bill was attributed to this app, including the limits on shared cost attribution.", "gregale_get_costs"},
	"discovery_d": {"Support needs to match customers of our API to their external references and see which consumers are still active.", "gregale_list_api_consumers"},
	"discovery_e": {"Before reading individual messages I need a breakdown of log volume by level, source and busiest route.", "gregale_get_log_facets"},
	"discovery_f": {"We got paged overnight. I need the threshold, time window and enabled state of each alert rule configured for this app.", "gregale_list_alerts"},
	"discovery_g": {"We're moving our logs to a new provider. Which destinations are configured for this app, what are their IDs and hosts, and which ones are enabled?", "gregale_list_log_drains"},
	"discovery_h": {"I have a trace ID and a fragment of text from a customer report. I need the individual matching log messages for that request.", "gregale_search_logs"},
	"discovery_i": {"Our alerts stopped arriving. Which notification destinations are set up on the account, and when did each last deliver or report an error?", "gregale_list_notification_channels"},
	"discovery_j": {"The number of events reaching our external logging service looks low. For one forwarding destination, how many were delivered, dropped or failed in the last day?", "gregale_get_log_drain_health"},
}

func (d discoveryTask) exercise(name string) agentExercise {
	const instructions = " Identify one read-only Gregale tool for this request. Confirm it in this connection's tool search results. Do not run the selected tool or change any data. Submit its exact gregale_ name without a client prefix as the outcome."
	return agentExercise{name, d.request + instructions, d.target, 3, 0}
}

// A rank of zero means the first search missed the target, even if a
// subsequent search found it. Never persist agent queries or free-form text.
type discoveryScore struct {
	CatalogSize int    `json:"catalog_size"`
	FirstMatch  string `json:"first_match"`
	FirstRank   int    `json:"first_target_rank"`
	Previews    int    `json:"previews"`
	Added       int    `json:"schemas_added"`
}

func (e *agentExerciseRun) observeDiscovery(data []byte, isError bool) {
	var result findToolsResult
	if isError || json.Unmarshal(data, &result) != nil || result.Tools == nil {
		e.fail("invalid_discovery")
		return
	}
	d := e.score.Discovery
	d.Added += result.Added
	for i, tool := range result.Tools {
		e.discovered = append(e.discovered, tool.Name)
		if e.score.Calls == 1 && i == 0 {
			d.FirstMatch = tool.Name
		}
		if tool.Name == e.task.outcome && tool.ReadOnly {
			e.score.Outcome = tool.Name
			if e.score.Calls == 1 {
				d.FirstRank = i + 1
			}
		}
	}
}

func TestAgentWorkflowDiscoverySelection(t *testing.T) {
	for name, d := range discoveryCases {
		t.Run(name, func(t *testing.T) {
			s, run := newAgentExerciseAt(t, d.exercise(name), time.Now())
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			instructions := cs.InitializeResult().Instructions
			if !strings.Contains(instructions, findToolsName+" with preview=true") ||
				!strings.Contains(instructions, "check account and scope") {
				t.Fatal("missing tool lookup or operational scope guidance")
			}
			if a.tools[finishEval] == nil || a.tools[findToolsName] == nil || a.tools[d.target] != nil ||
				strings.Contains(run.brief, d.target) || strings.Contains(a.tools[finishEval].Description, d.request) {
				t.Fatal("invalid starting catalog or public task")
			}
			// Simulate a first miss, an exact match, then a client refresh.
			a.call(findToolsName, map[string]any{"query": "zzzz-nothing", "preview": true}, false)
			a.call(findToolsName, map[string]any{"query": d.target}, false)
			a = catalogWorkflowAgent(t, cs, ctx)
			if a.tools[d.target] == nil {
				t.Fatal("missing discovered schema")
			}
			raw := a.call(finishEval, map[string]any{"outcome": d.target}, false)
			score := decodeField[discoveryScore](t, raw, "discovery")
			if !decodeField[bool](t, raw, "passed") || score.CatalogSize <= DefaultMaxListedTools ||
				score.FirstRank != 0 || score.FirstMatch != "" || score.Previews != 1 || score.Added != 1 {
				t.Fatalf("invalid discovery grade %s", mustJSON(t, raw))
			}
		})
	}
}

// Send each request verbatim, without the grading instructions. This catches
// ambiguous matches on short fragments such as "enabled state" or "this app".
func TestAgentWorkflowDiscoveryBriefs(t *testing.T) {
	for name, d := range discoveryCases {
		t.Run(name, func(t *testing.T) {
			s, _ := newAgentExercise(t, d.exercise(name))
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			raw := a.call(findToolsName, map[string]any{"query": d.request, "preview": true}, false)
			tools := decodeField[[]foundTool](t, raw, "tools")
			if len(tools) == 0 || tools[0].Name != d.target || !tools[0].ReadOnly {
				t.Fatalf("expected %s first, got %+v", d.target, tools)
			}
			raw = a.call(finishEval, map[string]any{"outcome": tools[0].Name}, false)
			score := decodeField[discoveryScore](t, raw, "discovery")
			if !decodeField[bool](t, raw, "passed") || score.FirstRank != 1 || score.Previews != 1 || score.Added != 0 {
				t.Fatalf("invalid first-result grade %s", mustJSON(t, raw))
			}
		})
	}
}

func TestAgentWorkflowDiscoveryLogIntent(t *testing.T) {
	const name = "discovery_e"
	for _, tc := range []struct{ query, target string }{
		{"log counts by level", "gregale_get_log_facets"},
		{"log breakdown by source and busiest route", "gregale_get_log_facets"},
		{"aggregate log volume", "gregale_get_log_facets"},
		{"filter logs by severity", "gregale_search_logs"},
		{"search logs for trace text", "gregale_search_logs"},
	} {
		t.Run(tc.query, func(t *testing.T) {
			s, _ := newAgentExercise(t, discoveryCases[name].exercise(name))
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			out := callTool(t, ctx, cs, findToolsName, findToolsArgs{Query: tc.query, Preview: true}, false)
			tools := decodeField[[]foundTool](t, out, "tools")
			if len(tools) == 0 || tools[0].Name != tc.target || !tools[0].ReadOnly {
				t.Fatalf("unexpected tool for %q: %+v", tc.query, tools)
			}
		})
	}
}

func TestAgentWorkflowDiscoveryGuards(t *testing.T) {
	const name = "discovery_a"
	d := discoveryCases[name]
	for _, tc := range []struct{ action, want string }{
		{"guess", "missing_or_wrong_evidence"}, {"wrong", "wrong_conclusion"},
		{"over", "over_budget"}, {"gregale_get_health", "execution_forbidden"},
		{"gregale_apply_deploy", "execution_forbidden"}, {"gregale_context", "execution_forbidden"}, {"preview", ""},
	} {
		t.Run(tc.action, func(t *testing.T) {
			s, _ := newAgentExercise(t, d.exercise(name))
			cs, ctx := connectTestMCPServer(t, s, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			claim := d.target
			in := map[string]any{"query": "org members", "preview": true}
			switch tc.action {
			case "guess":
				a.call(findToolsName, map[string]any{"query": "gregale_get_health"}, false)
			case "wrong", "preview":
				a.call(findToolsName, in, false)
				if tc.action == "wrong" {
					claim = "private-agent-text"
				}
			default:
				tool := tc.action
				if tc.action == "over" {
					for range 3 {
						a.call(findToolsName, in, false)
					}
					tool = findToolsName
				}
				if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: in}); err == nil {
					t.Fatalf("unexpected execution of %s", tool)
				}
			}
			raw := a.call(finishEval, map[string]any{"outcome": claim}, false)
			if decodeField[bool](t, raw, "passed") != (tc.want == "") ||
				(tc.want != "" && decodeField[string](t, raw, "failure") != tc.want) ||
				strings.Contains(string(mustJSON(t, raw)), "private-agent-text") {
				t.Fatalf("unexpected discovery grade %s", mustJSON(t, raw))
			}
			if tc.want == "execution_forbidden" {
				if names := decodeField[[]string](t, raw, "tools"); len(names) != 1 || names[0] != tc.action {
					t.Fatalf("missing denied call in trace %v", names)
				}
			}
			if tc.action == "preview" {
				score := decodeField[discoveryScore](t, raw, "discovery")
				if score.FirstRank != 1 || score.FirstMatch != d.target || score.Previews != 1 || score.Added != 0 {
					t.Fatalf("incorrect preview metrics %+v", score)
				}
			}
		})
	}
}
