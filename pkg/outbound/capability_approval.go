package outbound

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Run approvals (ADR-20261027090016 amendment 2): a call to a tool in
// approve mode is held here until the seller decides through apid. The held
// call is a silent relay connection, so the run's VM waits in the
// model-wait pause (ADR-20261027090012), unbilled.

// Approval outcomes, as agent_approvals_total labels them.
const (
	ApprovalApproved  = "approved"
	ApprovalDenied    = "denied"
	ApprovalExpired   = "expired"
	ApprovalAbandoned = "abandoned"
	// ApprovalRefused: the run could not ask (too many pending, or too
	// close to its deadline).
	ApprovalRefused = "refused"
)

// approvalGrace is how long after expiry outboundd still reads a decision:
// apid accepts one while now() < expires_at by its own transaction clock, so
// a decision can commit a moment after expiry.
const approvalGrace = 5 * time.Second

// ToolApprovalRequest is one held call, as the seller sees it.
type ToolApprovalRequest struct {
	Tool             string
	ArgumentsSHA256  string
	ArgumentsSummary string
	// Reason is why the call waits: an api.AgentRunApprovalReason* value.
	// Detail is what the rule or the limit that holds it says.
	Reason, Detail string
	// Approver is who may decide besides the seller: api.AgentApproverCustomer
	// lets the run's tenant.
	Approver string
	// Check the current count without charging the call. A nil budget
	// preserves the approval flow for tools without search preflight.
	ToolCallBudget *int
}

// ToolApproval is a written request.
type ToolApproval struct {
	ID        string
	ExpiresAt time.Time
}

// ErrApprovalRefused is RequestApproval's answer when the run may not ask:
// it already has AgentRunApprovalsPendingMax waiting, or its deadline is too
// close for a decision to arrive.
var ErrApprovalRefused = errors.New("approval refused")

var errApprovalBudget = errors.New("tool call budget exhausted before approval")

// AgentApprovalStore keeps a run's approval requests. outboundd writes them;
// apid writes the decision.
type AgentApprovalStore interface {
	// RequestApproval writes the request and queues its webhook, or returns
	// ErrApprovalRefused or errApprovalBudget.
	RequestApproval(ctx context.Context, run AgentRunIdentity, req ToolApprovalRequest) (ToolApproval, error)
	// ApprovalDecision returns the decision ("approve" or "deny"), or "" while
	// there is none.
	ApprovalDecision(ctx context.Context, run AgentRunIdentity, approvalID string) (string, error)
	// ReleaseApproval records that the call stopped waiting, which ends the
	// wait's deadline credit (ADR-20261027090016 amendment 3).
	ReleaseApproval(ctx context.Context, run AgentRunIdentity, approvalID string) error
}

// approvalReleaseTimeout bounds the write that ends a wait; it runs after
// the call's own context may be gone.
const approvalReleaseTimeout = 5 * time.Second

func newApprovalCounter() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{Name: "agent_approvals_total",
		Help: "Agent run tool calls held for the seller's approval, by outcome (ADR-20261027090016 amendment 2)."},
		[]string{"outcome"})
}

func (m *CapabilityMetrics) approval(outcome string) {
	if m != nil && m.approvals != nil {
		m.approvals.WithLabelValues(outcome).Inc()
	}
}

// approvalRequest describes a call for the seller: the arguments' digest and
// as much of them as fits the summary bound, cut on a rune boundary.
// Arguments that are not valid UTF-8 get no summary; the digest still names
// them.
//
// Both are of the arguments as apid receives them, not as the agent wrote
// them: the forward sends them compact (encodeRunToolCall), and apid checks
// the approval against the digest of what arrived. A digest of the agent's
// own bytes matched only for an agent that already wrote compact JSON, so an
// approved call was refused. The summary is the same text, which is what
// AgentRunArgumentsIncomplete compares the digest with.
func approvalRequest(tool string, args []byte) ToolApprovalRequest {
	args = forwardedArguments(args)
	sum := sha256.Sum256(args)
	var summary string
	if utf8.Valid(args) {
		summary = safetext.Truncate(string(args), api.AgentRunApprovalSummaryMaxBytes)
	}
	return ToolApprovalRequest{Tool: tool, ArgumentsSHA256: hex.EncodeToString(sum[:]), ArgumentsSummary: summary}
}

// forwardedArguments are args as the forward to apid carries them: without
// insignificant whitespace. Arguments that are not JSON are refused before
// any forward, so they keep their own bytes.
func forwardedArguments(args []byte) []byte {
	var out bytes.Buffer
	if len(args) == 0 || json.Compact(&out, args) != nil {
		return args
	}
	return out.Bytes()
}

// awaitApproval holds the call until the seller decides, the request
// expires or the run goes away. It returns the approval's ID when the call
// may run, for apid to check again, or the error result the agent sees.
func (g *CapabilityGateway) awaitApproval(ctx context.Context, cr capabilityRun, tool string, why agenttools.CallDecision, args []byte) (*mcp.CallToolResult, string, error) {
	req := approvalRequest(tool, args)
	req.Reason, req.Detail, req.Approver = why.Reason, why.Detail, cr.caps.Policy.Approver(tool)
	began := time.Now()
	if tool == api.AgentCapabilityWebSearch {
		budget := cr.caps.Policy.ToolCallBudget(cr.caps.Plan)
		req.ToolCallBudget = &budget
	}
	outcome, approval, err := g.hold(ctx, cr, req, nil)
	if errors.Is(err, errApprovalBudget) && req.ToolCallBudget != nil {
		return g.budgetExhausted(ctx, cr, tool, *req.ToolCallBudget, began), "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if outcome == ApprovalApproved {
		return nil, approval.ID, nil
	}
	return errorResult(unapproved(tool, outcome, approval)), "", nil
}

// unapproved is what the agent reads when a person did not approve its call.
func unapproved(tool, outcome string, approval ToolApproval) string {
	switch outcome {
	case ApprovalRefused:
		return fmt.Sprintf("%s needs the seller's approval, and this run cannot ask now: it has %d calls waiting or too little time left",
			tool, api.AgentRunApprovalsPendingMax)
	case ApprovalDenied:
		return fmt.Sprintf("the seller denied this %s call (approval %s)", tool, approval.ID)
	default:
		return fmt.Sprintf("no one approved this %s call before %s (approval %s)", tool, approval.ExpiresAt.UTC().Format(time.RFC3339), approval.ID)
	}
}

// hold asks a person and waits for the answer: approved, denied, expired, or
// refused when the run cannot ask. opened, if set, runs once the request
// exists and before the wait; its error ends the wait.
func (g *CapabilityGateway) hold(ctx context.Context, cr capabilityRun, req ToolApprovalRequest, opened func(ToolApproval) error) (string, ToolApproval, error) {
	store, ok := g.Store.(AgentApprovalStore)
	if !ok {
		return "", ToolApproval{}, errors.New("capability gateway: the store keeps no approvals")
	}
	approval, err := store.RequestApproval(ctx, cr.run, req)
	if errors.Is(err, ErrApprovalRefused) {
		g.Metrics.approval(ApprovalRefused)
		g.note(ctx, cr.run, api.AgentRunEventToolRefused, runEvent{Tool: req.Tool, Reason: refusedApproval})
		return ApprovalRefused, approval, nil
	}
	if err != nil {
		return "", approval, fmt.Errorf("capability gateway: request approval: %w", err)
	}
	g.note(ctx, cr.run, api.AgentRunEventApprovalRequested, runEvent{Tool: req.Tool, ApprovalID: approval.ID, Reason: req.Reason, Detail: req.Detail})
	closed := func(outcome string) {
		g.Metrics.approval(outcome)
		g.note(ctx, cr.run, api.AgentRunEventApprovalClosed, runEvent{Tool: req.Tool, ApprovalID: approval.ID, Outcome: outcome})
	}
	defer func() {
		// A failed write only lets the credit run on to the decision or the
		// expiry, which the cap bounds.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approvalReleaseTimeout)
		defer cancel()
		_ = store.ReleaseApproval(rctx, cr.run, approval.ID)
	}()
	if opened != nil {
		if err := opened(approval); err != nil {
			closed(ApprovalAbandoned)
			return ApprovalAbandoned, approval, err
		}
	}
	outcome, err := g.awaitDecision(ctx, store, cr.run, approval)
	closed(outcome)
	return outcome, approval, err
}

func (g *CapabilityGateway) awaitDecision(ctx context.Context, store AgentApprovalStore, run AgentRunIdentity, approval ToolApproval) (string, error) {
	poll := g.ApprovalPoll
	if poll <= 0 {
		poll = time.Duration(api.AgentRunApprovalPollMillis) * time.Millisecond
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		decision, err := store.ApprovalDecision(ctx, run, approval.ID)
		switch {
		case err != nil && ctx.Err() == nil:
			return ApprovalAbandoned, fmt.Errorf("capability gateway: read approval: %w", err)
		case decision == api.AgentRunApprovalDecisionApprove:
			return ApprovalApproved, nil
		case decision == api.AgentRunApprovalDecisionDeny:
			return ApprovalDenied, nil
		case g.now().After(approval.ExpiresAt.Add(approvalGrace)):
			return ApprovalExpired, nil
		}
		select {
		case <-ctx.Done():
			return ApprovalAbandoned, ctx.Err()
		case <-ticker.C:
		}
	}
}

// selfAskingTool is a tool that asks a person by its own rules, once it knows
// what the person has to know, such as a price. The gateway does not hold its
// calls first, unless a rule or a limit of the version does.
type selfAskingTool interface {
	CapabilityTool
	asksItself()
}

// personAsker is what a selfAskingTool asks a person with.
type personAsker struct {
	// always: the agent's version has a person approve every call.
	always bool
	// ask is hold, for this call.
	ask func(ctx context.Context, reason, detail string, opened func(ToolApproval) error) (string, ToolApproval, error)
}

type personAskerKey struct{}

// withPersonAsker lets the call of a selfAskingTool ask, and reports whether
// the gateway still has to hold it.
func (g *CapabilityGateway) withPersonAsker(ctx context.Context, cr capabilityRun, tool CapabilityTool, decision agenttools.CallDecision, args []byte) (context.Context, bool) {
	holds := decision.Mode == api.AgentCapabilityApprove
	if _, ok := tool.(selfAskingTool); !ok {
		return ctx, holds
	}
	always := holds && (decision.Reason == api.AgentRunApprovalReasonPolicy || decision.Reason == api.AgentRunApprovalReasonTaint)
	asker := personAsker{always: always, ask: func(ctx context.Context, reason, detail string, opened func(ToolApproval) error) (string, ToolApproval, error) {
		req := approvalRequest(tool.Name(), args)
		// The account's money may be at stake, so its customers do not decide.
		req.Reason, req.Detail, req.Approver = reason, detail, api.AgentApproverSeller
		return g.hold(ctx, cr, req, opened)
	}}
	return context.WithValue(ctx, personAskerKey{}, asker), holds && !always
}

func (g *CapabilityGateway) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// approvalWait is how long a held request may take: the longest approval
// wait plus the tool's own run.
func (g *CapabilityGateway) approvalWait() time.Duration {
	return time.Duration(api.AgentRunApprovalTimeoutSec)*time.Second + approvalGrace + g.toolTimeout() + time.Minute
}

// runToolApprovalKey carries the approval a held call was let through on,
// from the gateway's handler to the catalog tool that asks apid to admit it.
type runToolApprovalKey struct{}

func withRunToolApproval(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, runToolApprovalKey{}, id)
}

// runToolApproval is the approval the call was let through on, or "".
func runToolApproval(ctx context.Context) string {
	id, _ := ctx.Value(runToolApprovalKey{}).(string)
	return id
}
