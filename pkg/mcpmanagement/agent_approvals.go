package mcpmanagement

import (
	"context"
	"errors"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// An agent key's risky request waits for a person (ADR-20261104140058). The
// bridge passes the request on to the agent, which waits for the decision
// with gregale_wait_for_approval and then repeats its own call; an agent
// reads what it already changed with gregale_agent_activity
// (ADR-20261107220000).
const (
	waitForApprovalTool = "gregale_wait_for_approval"
	agentActivityTool   = "gregale_agent_activity"
	agentBudgetTool     = "gregale_agent_budget"

	// maxApprovalWaitSeconds keeps one wait inside a tool call's time
	// budget; the agent calls again while the request is pending.
	maxApprovalWaitSeconds     = 50
	defaultApprovalWaitSeconds = 30
)

// approvalPollInterval is how often a wait asks whether a person decided.
var approvalPollInterval = 2 * time.Second

// toolApproval is the approval request behind approval_required,
// approval_denied or approval_expired.
type toolApproval struct {
	ID        string `json:"id"`
	Category  string `json:"category,omitempty"`
	ReviewURL string `json:"review_url,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
	Status    string `json:"status,omitempty"`
	Note      string `json:"note,omitempty"`
}

func (m *management) toolApprovalFrom(info *api.AgentApprovalPendingInfo) *toolApproval {
	if info == nil || info.ID == "" {
		return nil
	}
	clean := func(s string) string { return m.clean(s) }
	return &toolApproval{ID: clean(info.ID), Category: clean(info.Category), ReviewURL: clean(info.ReviewURL),
		ExpiresAt: clean(info.ExpiresAt), Status: clean(info.Status), Note: clean(info.Note)}
}

// approvalRecovery tells the agent what to do about an approval: wait for
// the decision and then repeat its own call, or stop and tell the person.
func (m *management) approvalRecovery(p ToolError) Recovery {
	switch p.Code {
	case api.CodeApprovalRequired:
		r := m.recoveryTool(Recovery{Action: "await_approval"}, waitForApprovalTool, map[string]any{"approval_id": p.Approval.ID})
		r.ReuseInputs = true
		return r
	case api.CodeApprovalDenied, api.CodeApprovalExpired:
		return Recovery{Action: "stop"}
	}
	return p.Recovery
}

type waitForApprovalArgs struct {
	ApprovalID  string `json:"approval_id" jsonschema:"approval.id from the error"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"1 to 50 (default 30)"`
}

type approvalWaitResult struct {
	SchemaVersion       int                              `json:"schema_version"`
	ApprovalID          string                           `json:"approval_id"`
	Status              string                           `json:"status"`
	Decided             bool                             `json:"decided"`
	Note                string                           `json:"note,omitempty"`
	ReviewURL           string                           `json:"review_url,omitempty"`
	ExpiresAt           string                           `json:"expires_at,omitempty"`
	Instruction         string                           `json:"instruction"`
	Recovery            Recovery                         `json:"recovery"`
	ComparisonExecution *api.ComparisonApprovalExecution `json:"comparison_execution,omitempty"`
}

type agentActivityArgs struct {
	Cursor string `json:"cursor,omitempty" jsonschema:"next_before from an earlier page"`
	Limit  int    `json:"limit,omitempty" jsonschema:"1 to 200 (default 50)"`
}

func registerAgentApprovals(s *mcp.Server, m *management) {
	register(s, m, waitForApprovalTool, "Wait for the person's decision or the result of an approved comparison advance. Follow the returned recovery action.", m.waitForApproval)
	register(s, m, agentActivityTool, "List this agent's last seven days of writes with status and approvals.", m.agentActivity)
	register(s, m, agentBudgetTool, "Read this agent's monthly always-on budget and committed cost.", m.agentBudget)
	register(s, m, planUndoTool, "Review undoing this agent's writes, newest first. Pass plan_digest to gregale_apply_undo.", m.planUndo)
	if m.opts.AllowWrites {
		registerTool(s, m, applyUndoTool, "Undo your own changes from a plan. If the connection asks approval for undo, production or delete changes, follow the approval_required recovery, then repeat this call with the same inputs.", false, m.applyUndo)
	}
}

// An agent undoes its own changes (ADR-20261112080601 §4): planning is
// free; applying waits for a person when the connection asks approval for
// undo, production or delete (ADR-20261104140058 amendment 2026-12-06).
const (
	planUndoTool  = "gregale_plan_undo"
	applyUndoTool = "gregale_apply_undo"
)

type undoArgs struct {
	Since      string   `json:"since,omitempty" jsonschema:"RFC3339 (default 24h ago, max 7d)"`
	Entries    []string `json:"entries,omitempty" jsonschema:"Activity IDs in place of since"`
	Force      bool     `json:"force,omitempty" jsonschema:"Include changes updated since"`
	PlanDigest string   `json:"plan_digest,omitempty" jsonschema:"Digest of the reviewed undo plan"`
}

func (a undoArgs) request() api.AgentUndoRequest {
	return api.AgentUndoRequest{Since: a.Since, Entries: a.Entries, Force: a.Force, PlanDigest: a.PlanDigest}
}

func (m *management) planUndo(ctx context.Context, args undoArgs) (any, error) {
	if args.PlanDigest != "" {
		return nil, invalid("invalid_argument", "plan_digest belongs to gregale_apply_undo")
	}
	return m.client.PlanSelfAgentUndo(ctx, args.request())
}

func (m *management) applyUndo(ctx context.Context, args undoArgs) (any, error) {
	if args.PlanDigest == "" {
		return nil, invalid("invalid_argument", "plan_digest is required: plan with gregale_plan_undo first")
	}
	return m.client.ApplySelfAgentUndo(ctx, args.request())
}

func (m *management) waitForApproval(ctx context.Context, args waitForApprovalArgs) (any, error) {
	if args.ApprovalID == "" {
		return nil, invalid("invalid_argument", "approval_id is required")
	}
	seconds := args.WaitSeconds
	if seconds == 0 {
		seconds = defaultApprovalWaitSeconds
	}
	if seconds < 1 || seconds > maxApprovalWaitSeconds {
		return nil, invalid("invalid_argument", "wait_seconds must be between 1 and 50")
	}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for {
		got, err := m.client.GetAgentApproval(ctx, args.ApprovalID)
		if err != nil {
			return nil, err
		}
		waiting := got.Status == api.AgentApprovalPending
		if e := got.ComparisonExecution; e != nil {
			waiting = e.Status == api.ComparisonApprovalQueued || e.Status == api.ComparisonApprovalApplying
		}
		if !waiting || !time.Now().Add(approvalPollInterval).Before(deadline) {
			return m.approvalWaitResult(got), nil
		}
		timer := time.NewTimer(approvalPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return m.approvalWaitResult(got), nil
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (m *management) approvalWaitResult(got api.AgentApprovalResponse) approvalWaitResult {
	out := approvalWaitResult{SchemaVersion: recoveryContractVersion, ApprovalID: m.clean(got.ID), Status: m.clean(got.Status),
		Note: m.clean(got.Note), ReviewURL: m.clean(got.ReviewURL), ExpiresAt: m.clean(got.ExpiresAt)}
	if e := got.ComparisonExecution; e != nil {
		out.ComparisonExecution = &api.ComparisonApprovalExecution{Status: m.clean(e.Status), AuditID: m.clean(e.AuditID), Code: m.clean(e.Code)}
		out.Decided = true
		out.Recovery = Recovery{Action: "stop"}
		switch e.Status {
		case api.ComparisonApprovalQueued, api.ComparisonApprovalApplying:
			out.Instruction = "Gregale is applying the reviewed advance. Wait for its audit receipt."
			out.Recovery = m.recoveryTool(Recovery{Action: "await_approval"}, waitForApprovalTool, map[string]any{"approval_id": got.ID})
		case api.ComparisonApprovalApplied:
			out.Instruction = "Gregale applied the reviewed advance. Report the audit receipt."
		case api.ComparisonApprovalStale:
			out.Instruction = "The rollout changed. Read the comparison and review the current stage."
		default:
			out.Instruction = "Gregale could not apply this advance. Open the approval page for its status."
		}
		return out
	}
	switch got.Status {
	case api.AgentApprovalPending:
		out.Instruction = "Still waiting for a person. Remind the user of the review link, then call this tool again."
		out.Recovery = m.recoveryTool(Recovery{Action: "await_approval"}, waitForApprovalTool, map[string]any{"approval_id": got.ID})
	case api.AgentApprovalApproved:
		out.Decided = true
		out.Instruction = "Approved. Repeat your original call once, with exactly the same inputs."
		out.Recovery = Recovery{Action: "retry_original", ReuseInputs: true}
	case api.AgentApprovalDenied:
		out.Decided = true
		out.Instruction = "Denied. Do not repeat the call; tell the user, with the person's note if there is one."
		out.Recovery = Recovery{Action: "stop"}
	case api.AgentApprovalConsumed:
		out.Decided = true
		out.Instruction = "This approval was already used by a call with the same inputs. Check gregale_agent_activity before doing it again."
		out.Recovery = Recovery{Action: "stop"}
	default:
		out.Decided = true
		out.Instruction = "Expired before anyone decided. Tell the user; ask again later only if they want you to."
		out.Recovery = Recovery{Action: "stop"}
	}
	return out
}

func (m *management) agentActivity(ctx context.Context, args agentActivityArgs) (any, error) {
	if args.Limit < 0 || args.Limit > api.MaxAgentActivityPage {
		return nil, invalid("invalid_argument", "limit must be between 1 and 200")
	}
	return m.client.AgentConnectionSelfActivity(ctx, args.Cursor, args.Limit)
}

type agentBudgetArgs struct{}

// agentBudget reads the calling agent's own budget (ADR-20261111114059).
func (m *management) agentBudget(ctx context.Context, _ agentBudgetArgs) (any, error) {
	return m.client.AgentConnectionSelfBudget(ctx)
}
