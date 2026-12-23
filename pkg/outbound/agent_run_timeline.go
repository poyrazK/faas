package outbound

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Run timelines (ADR-20261222121500): the gateway adds a run's tool calls,
// approvals and model calls to its ordered history. An event is best effort:
// it never fails or refuses a call.

// AgentRunTimeline appends to a run's timeline. The capability store and the
// spend ledger may implement it.
type AgentRunTimeline interface {
	AppendRunEvent(ctx context.Context, accountID, runID, eventType string, data []byte) error
}

// runEvent is an event's metadata. It must never hold a prompt, a tool's
// arguments or result, or a model's answer.
type runEvent struct {
	CallID         string `json:"call_id,omitempty"`
	Tool           string `json:"tool,omitempty"`
	Status         string `json:"status,omitempty"`
	Reason         string `json:"reason,omitempty"`
	ApprovalID     string `json:"approval_id,omitempty"`
	Outcome        string `json:"outcome,omitempty"`
	DurationMillis *int64 `json:"duration_ms,omitempty"`
}

// modelCallEvent is a model_call event's metadata.
type modelCallEvent struct {
	Provider       string `json:"provider"`
	Model          string `json:"model,omitempty"`
	Outcome        string `json:"outcome"`
	InputTokens    int64  `json:"input_tokens"`
	OutputTokens   int64  `json:"output_tokens"`
	CostMillicents int64  `json:"cost_millicents"`
}

// How a tool call ended, as tool_finished reports it.
const (
	toolCallOK       = "ok"
	toolCallError    = "error"
	toolCallFailed   = "failed"
	toolCallWithheld = "withheld"
)

// Reasons of a tool_refused event beside the Capability* decisions.
const (
	refusedApproval    = "approval_unavailable"
	refusedUnavailable = "unavailable"
)

const (
	runEventTimeout  = 2 * time.Second
	runEventModelMax = 128
)

func appendRunEvent(ctx context.Context, store any, run AgentRunIdentity, eventType string, event any) {
	timeline, ok := store.(AgentRunTimeline)
	if !ok {
		return
	}
	data, err := json.Marshal(event)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), runEventTimeout)
	defer cancel()
	_ = timeline.AppendRunEvent(ctx, run.AccountID, run.RunID, eventType, data)
}

func (g *CapabilityGateway) note(ctx context.Context, run AgentRunIdentity, eventType string, event runEvent) {
	appendRunEvent(ctx, g.Store, run, eventType, event)
}

// noteToolCall records that a call started and returns the func that records
// how it ended.
func (g *CapabilityGateway) noteToolCall(ctx context.Context, run AgentRunIdentity, tool string) func(status string) {
	began := time.Now()
	event := runEvent{CallID: uuid.NewString(), Tool: tool, ApprovalID: runToolApproval(ctx)}
	g.note(ctx, run, api.AgentRunEventToolStarted, event)
	return func(status string) {
		took := time.Since(began).Milliseconds()
		g.note(ctx, run, api.AgentRunEventToolFinished, runEvent{CallID: event.CallID, Tool: tool, Status: status, DurationMillis: &took})
	}
}

// noteModelCall records a run's settled model call at the cost its spend cap
// was charged.
func (h *Handler) noteModelCall(ctx context.Context, integration Integration, usage AIUsage, outcome AIUsageOutcome, cost int64) {
	run, ok := relayAgentRunFromContext(ctx)
	if !ok {
		return
	}
	// The provider names the model, so the name is bounded and made storable.
	model := strings.ReplaceAll(strings.ToValidUTF8(usage.Model, ""), "\x00", "")
	appendRunEvent(ctx, h.AgentRunSpend, run, api.AgentRunEventModelCall, modelCallEvent{Provider: string(integration.AIProvider),
		Model: safetext.Truncate(model, runEventModelMax), Outcome: string(outcome),
		InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CostMillicents: max(cost, 0)})
}

// AppendRunEvent adds one event to the run's timeline; a full timeline counts
// it instead.
func (a *PostgresAgentRuns) AppendRunEvent(ctx context.Context, accountID, runID, eventType string, data []byte) error {
	if _, err := a.pool.Exec(ctx, `SELECT append_agent_run_event($1::uuid, $2::uuid, $3, $4::jsonb, $5)`,
		runID, accountID, eventType, string(data), int64(api.AgentRunTimelineEventsMax)); err != nil {
		return fmt.Errorf("append agent run event: %w", err)
	}
	return nil
}

var _ AgentRunTimeline = (*PostgresAgentRuns)(nil)
