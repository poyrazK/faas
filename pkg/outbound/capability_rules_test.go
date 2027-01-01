package outbound

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// fakeLimitStore counts limited calls in memory.
type fakeLimitStore struct {
	fakeApprovalStore
	used  int
	total string
	// raced: other calls take the room between the check and the count.
	raced bool
}

func (f *fakeLimitStore) sum() string {
	if f.total == "" {
		return "0"
	}
	return f.total
}

func (f *fakeLimitStore) ToolLimitReached(_ context.Context, _ AgentRunIdentity, use ToolUse) (bool, error) {
	return agenttools.OverLimit(use.Limit, f.used, f.sum(), use.Amount), nil
}

func (f *fakeLimitStore) ReserveLimitedToolCall(ctx context.Context, run AgentRunIdentity, budget int, readsOnly bool, use ToolUse) (ReservedCall, error) {
	if f.raced {
		f.raced, f.used = false, use.Limit.Calls
	}
	over := agenttools.OverLimit(use.Limit, f.used, f.sum(), use.Amount)
	if over && (!use.Approved || use.Limit.EffectiveOver() != api.AgentCapabilityApprove) {
		return CallOverLimit, nil
	}
	if ok, err := f.ReserveToolCall(ctx, run, budget, readsOnly); err != nil || !ok {
		return CallOverBudget, err
	}
	f.used++
	return CallReserved, nil
}

// adr: 20261228090000 — a rule on a call's arguments lets it run, holds it or
// refuses it, and a tool's limit counts only the calls that ran.
func TestCapabilityGatewayToolRules(t *testing.T) {
	when := func(op, value string) []api.AgentToolCondition {
		return []api.AgentToolCondition{{Argument: "amount", Op: op, Value: json.RawMessage(value)}}
	}
	rules := []api.AgentToolRule{{Tool: "web_fetch", When: when("at_most", "100"), Mode: "allow"},
		{Tool: "web_fetch", When: when("more_than", "1000"), Mode: "deny", Reason: "large refunds go to finance"}}
	limit := func(over string) []api.AgentToolLimit {
		return []api.AgentToolLimit{{Tool: "web_fetch", Calls: 2, Sum: &api.AgentToolSum{Argument: "amount", Max: "500"}, Over: over}}
	}
	for _, tc := range []struct {
		name   string
		limits []api.AgentToolLimit
		used   int
		total  string
		raced  bool
		args   string
		ran    bool
		reason string // of the approval, or empty when nobody was asked
		want   string
	}{
		{"small runs alone", nil, 0, "", false, `{"amount":50}`, true, "", "ran for"},
		{"middle asks", nil, 0, "", false, `{"amount":500}`, true, "policy", "ran for"},
		{"large is refused", nil, 0, "", false, `{"amount":5000}`, false, "", "large refunds go to finance"},
		{"unreadable asks", nil, 0, "", false, `{"amount":"50"}`, true, "rule", "ran for"},
		{"under the limit", limit(""), 1, "400", false, `{"amount":50}`, true, "", "ran for"},
		{"calls used up", limit(""), 2, "10", false, `{"amount":50}`, false, "", "at most 2 calls and a total amount of 500"},
		{"sum used up", limit(""), 1, "460", false, `{"amount":50}`, false, "", "limit refuses"},
		{"nobody is asked past a hard limit", limit(""), 2, "10", false, `{"amount":500}`, false, "", "limit refuses"},
		{"past a limit that asks", limit("approve"), 2, "10", false, `{"amount":50}`, true, "limit", "ran for"},
		{"another call was faster", limit(""), 0, "", true, `{"amount":50}`, false, "", "limit refuses"},
		{"another call was faster and a person decides", limit("approve"), 0, "", true, `{"amount":50}`, true, "limit", "ran for"},
		{"approved before another call was faster", limit("approve"), 0, "", true, `{"amount":500}`, true, "policy", "ran for"},
		{"waits anyway and past a limit", limit("approve"), 2, "10", false, `{"amount":500}`, true, "policy", "ran for"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := approve("web_fetch")
			policy.Rules, policy.Limits = rules, tc.limits
			store := &fakeLimitStore{fakeApprovalStore: fakeApprovalStore{fakeCapabilityStore: fakeCapabilityStore{running: true,
				caps: AgentRunCapabilities{Policy: policy, Plan: api.PlanPro}}, expires: time.Now().Add(time.Hour),
				decide: func(int) string { return api.AgentRunApprovalDecisionApprove }}, used: tc.used, total: tc.total, raced: tc.raced}
			tool := &fakeTool{name: "web_fetch", enabled: true}
			srv, gateway := serveCapabilityGateway(t, store, tool)
			gateway.ApprovalPoll = time.Millisecond
			result, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: "web_fetch", Arguments: json.RawMessage(tc.args)})
			if err != nil {
				t.Fatal(err)
			}
			text := result.Content[0].(*mcp.TextContent).Text
			if result.IsError == tc.ran || (tool.got != nil) != tc.ran || !strings.Contains(text, tc.want) {
				t.Fatalf("error=%v ran=%v %q", result.IsError, tool.got != nil, text)
			}
			reason := ""
			if len(store.requests) > 0 {
				reason = store.requests[0].Reason
			}
			if tc.name == "approved before another call was faster" && len(store.requests) != 2 {
				t.Errorf("asked %d times; the first approval said nothing of the limit", len(store.requests))
			}
			if tc.name == "waits anyway and past a limit" && !strings.Contains(store.requests[0].Detail, "at most 2 calls") {
				t.Errorf("the approval hides the limit: %q", store.requests[0].Detail)
			}
			if reason != tc.reason {
				t.Errorf("asked for %q, want %q", reason, tc.reason)
			}
			if (store.calls == 1) != tc.ran {
				t.Errorf("counted %d calls", store.calls)
			}
		})
	}
}
