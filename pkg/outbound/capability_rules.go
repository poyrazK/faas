package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
)

// Tool rules and limits (ADR-20261228090000): what a version's policy says
// about a call from its arguments, and how much of a tool one run may use.

// ToolUse is what a call counts against its tool's limit.
type ToolUse struct {
	Tool  string
	Limit api.AgentToolLimit
	// Amount is the decimal the call adds to the limit's sum.
	Amount string
	// Approved: a person let this call through, which a limit that asks
	// accepts. One that refuses does not.
	Approved bool
}

// AgentToolLimitStore counts the use of limited tools.
type AgentToolLimitStore interface {
	// ToolLimitReached reports whether the call would pass its limit now. It
	// counts nothing.
	ToolLimitReached(ctx context.Context, run AgentRunIdentity, use ToolUse) (bool, error)
	// ReserveLimitedToolCall is ReserveToolCall for a limited tool: it counts
	// the call against the run's budget and the tool's limit, or neither.
	ReserveLimitedToolCall(ctx context.Context, run AgentRunIdentity, budget int, readsOnly bool, use ToolUse) (ReservedCall, error)
}

// ReservedCall says whether a call was counted, and if not, what stopped it.
type ReservedCall int

const (
	CallReserved ReservedCall = iota
	CallOverBudget
	CallOverLimit
)

var errNoLimitStore = errors.New("capability gateway: the store counts no tool limits")

// decided is what the policy says about one call, with its limit when the
// tool has one.
type decided struct {
	agenttools.CallDecision
	use *ToolUse
}

// decide applies the policy to a call before anybody is asked about it. A
// limit that is already reached makes the decision stricter.
func (g *CapabilityGateway) decide(ctx context.Context, cr capabilityRun, tool string, args json.RawMessage) (decided, error) {
	policy := cr.caps.Policy
	d := decided{CallDecision: agenttools.DecideCall(policy, tool, args, cr.caps.Taint != "")}
	limit, limited := policy.ToolLimit(tool)
	if !limited || d.Mode == api.AgentCapabilityDeny || agenttools.Closes(tool, args) {
		return d, nil
	}
	store, ok := g.Store.(AgentToolLimitStore)
	if !ok {
		return d, errNoLimitStore
	}
	amount, readable := agenttools.LimitAmount(limit, args)
	d.use = &ToolUse{Tool: tool, Limit: limit, Amount: amount}
	over, err := store.ToolLimitReached(ctx, cr.run, *d.use)
	if err != nil {
		return d, fmt.Errorf("capability gateway: tool limit unavailable: %w", err)
	}
	d.CallDecision = agenttools.ApplyLimit(policy, limit, d.CallDecision, over, readable)
	return d, nil
}

// reserve counts the call against the run's budget and its tool's limit.
func (g *CapabilityGateway) reserve(ctx context.Context, cr capabilityRun, tool string, budget int, args json.RawMessage, use *ToolUse) (ReservedCall, error) {
	readsOnly := agenttools.ReadsOnly(cr.caps.Policy, tool, args)
	if use == nil {
		ok, err := g.Store.ReserveToolCall(ctx, cr.run, budget, readsOnly)
		if err != nil || ok {
			return CallReserved, err
		}
		return CallOverBudget, nil
	}
	store, ok := g.Store.(AgentToolLimitStore)
	if !ok {
		return CallReserved, errNoLimitStore
	}
	return store.ReserveLimitedToolCall(ctx, cr.run, budget, readsOnly, *use)
}

// refuse answers a call that the policy refuses.
func (g *CapabilityGateway) refuse(ctx context.Context, cr capabilityRun, tool string, d agenttools.CallDecision) *mcp.CallToolResult {
	_ = g.Store.RecordDecision(context.WithoutCancel(ctx), cr.run, tool, CapabilityDenied)
	event := runEvent{Tool: tool, Reason: CapabilityDenied}
	text := taintRefusal(tool, cr.caps.Taint)
	if d.Reason == api.AgentRunApprovalReasonRule || d.Reason == api.AgentRunApprovalReasonLimit {
		event.Reason, event.Detail = d.Reason, d.Detail
		text = fmt.Sprintf("%s: this agent version's %s refuses the call: %s", tool, d.Reason, d.Detail)
	}
	g.note(ctx, cr.run, api.AgentRunEventToolRefused, event)
	return errorResult(text)
}

// limitTaken answers a call that found the limit free when it asked, and
// used up by another call when it was counted.
func (g *CapabilityGateway) limitTaken(ctx context.Context, cr capabilityRun, use ToolUse) *mcp.CallToolResult {
	return g.refuse(ctx, cr, use.Tool, agenttools.CallDecision{Mode: api.AgentCapabilityDeny,
		Reason: api.AgentRunApprovalReasonLimit, Detail: agenttools.DescribeLimit(use.Limit) + "; another call used the rest"})
}

// rulesNote tells the model that calls may be refused for their arguments.
func rulesNote(policy *api.AgentCapabilityPolicy, tool string) string {
	_, limited := policy.ToolLimit(tool)
	if !limited && len(policy.ToolRules(tool)) == 0 {
		return ""
	}
	return " Depending on its arguments and on earlier calls in this run, a call may run at once, wait for a person's approval, or be refused with the reason."
}
