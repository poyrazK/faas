package outbound

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// taintedBy is a store whose run has already read outside content.
func taintedBy(source string, policy *api.AgentCapabilityPolicy, decision string) *fakeApprovalStore {
	return &fakeApprovalStore{fakeCapabilityStore: fakeCapabilityStore{running: true,
		caps: AgentRunCapabilities{Policy: policy, Plan: api.PlanPro, Taint: source}},
		expires: time.Now().Add(time.Hour), decide: func(int) string { return decision }}
}

func callAction(t *testing.T, cs *mcp.ClientSession, tool, action string) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"action": action}})
	if err != nil {
		t.Fatalf("%s %s: %v", tool, action, err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

// adr: 20261027090016 amendment 5 — a page the run read taints it, and the
// next call that acts waits for the seller although the policy allows it.
func TestCapabilityGatewayTaintHoldsActingCalls(t *testing.T) {
	policy := allow(agenttools.NameBrowser)
	store := taintedBy("", policy, api.AgentRunApprovalDecisionApprove)
	srv, metrics := serveApprovals(t, store, &fakeTool{name: agenttools.NameBrowser, enabled: true})
	cs := connect(t, srv)

	if text, isErr := callAction(t, cs, agenttools.NameBrowser, "open"); isErr {
		t.Fatalf("open: %s", text)
	}
	if !slices.Equal(store.taints, []string{agenttools.NameBrowser}) || testutil.ToFloat64(metrics.tainted) != 1 {
		t.Fatalf("taints %v", store.taints)
	}
	if _, isErr := callAction(t, cs, agenttools.NameBrowser, "snapshot"); isErr || len(store.requests) != 0 {
		t.Fatalf("a reading call asked for approval: %v", store.requests)
	}
	if text, isErr := callAction(t, cs, agenttools.NameBrowser, "click"); isErr {
		t.Fatalf("approved click: %s", text)
	}
	if len(store.requests) != 1 || store.requests[0].Reason != api.AgentRunApprovalReasonTaint {
		t.Fatalf("requests %+v", store.requests)
	}
	// ADR-20261224110000: open and snapshot only read; the click acted.
	if !slices.Equal(store.readOnly, []bool{true, true, false}) {
		t.Errorf("calls counted as read-only %v, want open, snapshot and not click", store.readOnly)
	}
	if len(store.taints) != 1 {
		t.Errorf("a tainted run was marked again: %v", store.taints)
	}
}

func TestCapabilityGatewayTaintModeDeny(t *testing.T) {
	policy := allow(agenttools.NameSandbox)
	policy.TaintMode = api.AgentCapabilityDeny
	store := taintedBy(api.AgentRunTaintGitHub, policy, "")
	tool := &fakeTool{name: agenttools.NameSandbox, enabled: true}
	srv, _ := serveApprovals(t, store, tool)
	text, isErr := callAction(t, connect(t, srv), agenttools.NameSandbox, "exec")
	if !isErr || !strings.Contains(text, "taint_mode") || tool.got != nil || store.calls != 0 || len(store.requests) != 0 {
		t.Fatalf("%q error=%v ran=%v calls=%d requests=%v", text, isErr, tool.got != nil, store.calls, store.requests)
	}
	if !slices.Equal(store.decisions, []string{agenttools.NameSandbox + ":" + CapabilityDenied}) {
		t.Errorf("decisions %v", store.decisions)
	}
}

// The run must never see outside content that Gregale did not record.
func TestCapabilityGatewayWithholdsAnUnrecordedResult(t *testing.T) {
	store := &fakeCapabilityStore{running: true, taintErr: errors.New("down"),
		caps: AgentRunCapabilities{Policy: allow("web_fetch"), Plan: api.PlanPro}}
	srv := serveCapabilities(t, store, &fakeTool{name: "web_fetch", enabled: true})
	text, isErr := callText(t, connect(t, srv), "web_fetch")
	if !isErr || strings.Contains(text, "ran for "+capabilityTestRun.RunID) {
		t.Fatalf("%q error=%v", text, isErr)
	}
}
