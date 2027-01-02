package outbound

// adr: 20261226200000 §5

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/api"
)

func codePolicy(tools ...api.AgentCodeTool) *api.AgentCapabilityPolicy {
	return &api.AgentCapabilityPolicy{CodeTools: tools}
}

func askGateway(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return err.Error(), true
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func admitted(t *testing.T, text string) bool {
	t.Helper()
	var answer struct {
		CallID string `json:"call_id"`
	}
	return json.Unmarshal([]byte(text), &answer) == nil && uuid.Validate(answer.CallID) == nil
}

func TestAdmitCodeTool(t *testing.T) {
	refund := api.AgentCodeTool{Name: "refund"}
	lookup := api.AgentCodeTool{Name: "lookup", ReadOnly: true}
	ask := api.AgentCodeTool{Name: "refund", Mode: api.AgentCapabilityApprove}
	input := map[string]any{"id": "7"}
	for _, tc := range []struct {
		name     string
		policy   *api.AgentCapabilityPolicy
		taint    string
		decision string
		args     map[string]any
		want     string // "" is admitted
		asked    string // the approval's reason
		readOnly []bool
	}{
		{name: "a tool that acts", policy: codePolicy(refund), args: map[string]any{"tool": "refund", "input": input}, readOnly: []bool{false}},
		{name: "a tool that reads", policy: codePolicy(lookup), args: map[string]any{"tool": "lookup", "input": input}, readOnly: []bool{true}},
		{name: "a tool that reads, after outside content", policy: codePolicy(lookup), taint: "web_fetch",
			args: map[string]any{"tool": "lookup", "input": input}, readOnly: []bool{true}},
		{name: "approved", policy: codePolicy(ask), decision: api.AgentRunApprovalDecisionApprove,
			args: map[string]any{"tool": "refund", "input": input}, asked: api.AgentRunApprovalReasonPolicy, readOnly: []bool{false}},
		{name: "denied by a person", policy: codePolicy(ask), decision: api.AgentRunApprovalDecisionDeny,
			args: map[string]any{"tool": "refund", "input": input}, asked: api.AgentRunApprovalReasonPolicy, want: "denied this refund call"},
		{name: "acts after outside content", policy: codePolicy(refund), taint: "web_fetch", decision: api.AgentRunApprovalDecisionApprove,
			args: map[string]any{"tool": "refund", "input": input}, asked: api.AgentRunApprovalReasonTaint, readOnly: []bool{false}},
		{name: "taint_mode deny", policy: &api.AgentCapabilityPolicy{TaintMode: api.AgentCapabilityDeny, CodeTools: []api.AgentCodeTool{refund}},
			taint: "web_fetch", args: map[string]any{"tool": "refund", "input": input}, want: "taint_mode refuses"},
		{name: "not in this run's policy", policy: codePolicy(lookup), args: map[string]any{"tool": "refund", "input": input}, want: "may not call"},
		{name: "a gateway tool", policy: &api.AgentCapabilityPolicy{Tools: allow("web_fetch").Tools, CodeTools: []api.AgentCodeTool{lookup}},
			args: map[string]any{"tool": "web_fetch", "input": input}, want: "may not call"},
		{name: "no input", policy: codePolicy(refund), args: map[string]any{"tool": "refund"}, want: "must be a JSON object"},
		{name: "too much input", policy: codePolicy(refund), want: "at most",
			args: map[string]any{"tool": "refund", "input": map[string]any{"a": strings.Repeat("x", api.AgentCallerToolArgumentsMaxBytes)}}},
		{name: "NUL", policy: codePolicy(refund), args: map[string]any{"tool": "refund", "input": map[string]any{"a": "\x00"}}, want: "without NUL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := taintedBy(tc.taint, tc.policy, tc.decision)
			srv, _ := serveApprovals(t, store, &fakeTool{name: "web_fetch", enabled: true})
			text, isErr := askGateway(t, connect(t, srv), api.AgentAdmitTool, tc.args)
			if tc.want == "" && (isErr || !admitted(t, text)) || tc.want != "" && (!isErr || !strings.Contains(text, tc.want)) {
				t.Fatalf("%q error=%v, want %q", text, isErr, tc.want)
			}
			if !slices.Equal(store.readOnly, tc.readOnly) {
				t.Errorf("counted as read-only %v, want %v", store.readOnly, tc.readOnly)
			}
			if tc.asked == "" && len(store.requests) != 0 || tc.asked != "" && (len(store.requests) != 1 || store.requests[0].Reason != tc.asked) {
				t.Errorf("approvals %+v, want reason %q", store.requests, tc.asked)
			}
		})
	}
}

// The model must not see the two calls, and cannot call its tools around them.
func TestCodeToolsAreNotListed(t *testing.T) {
	policy := allow("web_fetch")
	policy.CodeTools = []api.AgentCodeTool{{Name: "refund"}}
	store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Policy: policy, Plan: api.PlanPro}}
	cs := connect(t, serveCapabilities(t, store, &fakeTool{name: "web_fetch", enabled: true}))
	if got := listed(t, cs); !slices.Equal(got, []string{"web_fetch"}) {
		t.Fatalf("listed %v", got)
	}
	if text, isErr := callText(t, cs, "refund"); !isErr || !slices.Equal(store.decisions, []string{"refund:" + CapabilityDenied}) {
		t.Fatalf("%q %v, decisions %v", text, isErr, store.decisions)
	}
	// An agent without tools of its own has no such calls.
	policy.CodeTools = nil
	if text, isErr := askGateway(t, connect(t, serveCapabilities(t, store)), api.AgentAdmitTool, map[string]any{"tool": "refund", "input": map[string]any{}}); !isErr {
		t.Fatalf("admitted: %q", text)
	}
}

func TestAdmitCodeToolBudgetAndTaint(t *testing.T) {
	policy := codePolicy(api.AgentCodeTool{Name: "read_mail", ReadOnly: true, Untrusted: true}, api.AgentCodeTool{Name: "refund"})
	policy.Budgets = &api.AgentCapabilityBudgets{ToolCalls: 2}
	store := taintedBy("", policy, api.AgentRunApprovalDecisionApprove)
	srv, metrics := serveApprovals(t, store, &fakeTool{name: "web_fetch", enabled: true})
	cs := connect(t, srv)
	call := func(tool string) (string, bool) {
		return askGateway(t, cs, api.AgentAdmitTool, map[string]any{"tool": tool, "input": map[string]any{}})
	}
	if text, isErr := call("read_mail"); isErr || !slices.Equal(store.taints, []string{"read_mail"}) {
		t.Fatalf("%q, taints %v", text, store.taints)
	}
	if text, isErr := call("refund"); isErr || len(store.requests) != 1 {
		t.Fatalf("%q, approvals %v", text, store.requests)
	}
	if text, isErr := call("read_mail"); !isErr || !strings.Contains(text, "has used its 2 tool calls") {
		t.Fatalf("over the budget: %q", text)
	}
	if got := testutil.ToFloat64(metrics.calls.WithLabelValues(capabilitySourceAgentCode, CapabilityBudget)); got != 1 {
		t.Errorf("budget refusals counted %v times", got)
	}
	// A run that Gregale cannot mark must not read outside content.
	broken := &fakeCapabilityStore{running: true, taintErr: errors.New("down"), caps: AgentRunCapabilities{Policy: policy, Plan: api.PlanPro}}
	text, isErr := askGateway(t, connect(t, serveCapabilities(t, broken)), api.AgentAdmitTool, map[string]any{"tool": "read_mail", "input": map[string]any{}})
	if !isErr {
		t.Fatalf("admitted without a mark: %q", text)
	}
}

func TestCodeToolTimeline(t *testing.T) {
	for _, record := range []bool{false, true} {
		store := &timelineStore{fakeApprovalStore: fakeApprovalStore{fakeCapabilityStore: fakeCapabilityStore{running: true,
			caps: AgentRunCapabilities{Policy: codePolicy(api.AgentCodeTool{Name: "refund"}), Plan: api.PlanPro, RecordContent: record}}}}
		cs := connect(t, serveCapabilities(t, store))
		text, isErr := askGateway(t, cs, api.AgentAdmitTool, map[string]any{"tool": "refund", "input": map[string]any{"id": "7"}})
		var answer map[string]string
		if isErr || json.Unmarshal([]byte(text), &answer) != nil {
			t.Fatal(text)
		}
		report := map[string]any{"tool": "refund", "call_id": answer["call_id"], "status": "ok", "duration_ms": 12, "result": "paid"}
		if text, isErr := askGateway(t, cs, api.AgentReportTool, report); isErr {
			t.Fatal(text)
		}
		for name, value := range map[string]any{"tool": "other", "call_id": "x", "status": "fine"} {
			bad := map[string]any{"tool": "refund", "call_id": answer["call_id"], "status": "ok", name: value}
			if _, isErr := askGateway(t, cs, api.AgentReportTool, bad); !isErr {
				t.Errorf("a report with %s %v was taken", name, value)
			}
		}
		if !slices.Equal(store.events, []string{"tool_started", "tool_finished:ok"}) || !strings.Contains(store.raw[1], `"duration_ms":12`) ||
			!strings.Contains(store.raw[0], answer["call_id"]) || !strings.Contains(store.raw[1], answer["call_id"]) {
			t.Fatalf("events %v, data %v", store.events, store.raw)
		}
		input, output := store.content[api.AgentRunEventToolStarted].Input.Text, store.content[api.AgentRunEventToolFinished].Output.Text
		if record != (input == `{"id":"7"}` && output == "paid") || !record && input+output != "" {
			t.Errorf("record_content %v kept %q and %q", record, input, output)
		}
	}
}
