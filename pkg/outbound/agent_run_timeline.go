package outbound

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// Run timelines (ADR-20261222121500): the gateway adds a run's tool calls,
// approvals and model calls to its ordered history. An event is best effort:
// it never fails or refuses a call.

// AgentRunTimeline appends to a run's timeline, with the event's content when
// it has any. The capability store and the spend ledger may implement it.
type AgentRunTimeline interface {
	AppendRunEvent(ctx context.Context, accountID, runID, eventType string, data []byte, content RunEventContent) error
}

// runEvent is an event's metadata. It must never hold a prompt, a tool's
// arguments or result, or a model's answer.
type runEvent struct {
	CallID string `json:"call_id,omitempty"`
	Tool   string `json:"tool,omitempty"`
	Status string `json:"status,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Detail is what the version's rule or limit says, never an argument.
	Detail         string `json:"detail,omitempty"`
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
	// Step numbers the call as guest-init counted it, for a run with
	// checkpoints. The guest names it, so it is a label only.
	Step int32 `json:"step,omitempty"`
	// StepMillis is how long before this event the step's checkpoint began:
	// what tools did since is not in it.
	StepMillis int64 `json:"step_ms,omitempty"`
	// The rest is ADR-20261222121500 amendment 2. The event is written when
	// the call ends, so it started DurationMillis earlier.
	DurationMillis    int64 `json:"duration_ms,omitempty"`
	FirstByteMillis   int64 `json:"first_byte_ms,omitempty"`
	CachedInputTokens int64 `json:"cached_input_tokens,omitempty"`
	// Cached: Gregale's response cache answered, and no provider was called.
	Cached bool `json:"cached,omitempty"`
	// Thread tells the conversations of one run apart, such as a subagent's.
	Thread string `json:"thread,omitempty"`
	// ToolCalls are the tools the answer called, and ToolResults the results
	// this call sent back, by the same IDs.
	ToolCalls   []runToolCall   `json:"tool_calls,omitempty"`
	ToolResults []runToolResult `json:"tool_results,omitempty"`
	// Loop is the loop the conversation ended in when it asked. The run is
	// out of it once a later call of the thread has none.
	Loop *modelCallLoop `json:"loop,omitempty"`
}

// modelCallLoop is a runLoop in a model_call event, whose thread's tool_calls
// already name its tools.
type modelCallLoop struct {
	Repeats int `json:"repeats"`
	Calls   int `json:"calls"`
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

func appendRunEvent(ctx context.Context, store any, run AgentRunIdentity, eventType string, event any, content RunEventContent) {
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
	_ = timeline.AppendRunEvent(ctx, run.AccountID, run.RunID, eventType, data, content)
}

func (g *CapabilityGateway) note(ctx context.Context, run AgentRunIdentity, eventType string, event runEvent) {
	appendRunEvent(ctx, g.Store, run, eventType, event, RunEventContent{})
}

// noteToolCall records that a call started, and returns the context to make it
// with and the func that records how it ended. The arguments and the result are kept only for a version that
// records content; a result the run never saw has no text.
func (g *CapabilityGateway) noteToolCall(ctx context.Context, cr capabilityRun, tool string, args []byte) (context.Context, func(status, result string)) {
	began := time.Now()
	callID := g.noteToolStarted(ctx, cr, tool, args)
	return withToolCall(ctx, callID), func(status, result string) {
		g.noteToolFinished(ctx, cr, tool, callID, status, result, time.Since(began).Milliseconds())
	}
}

func (g *CapabilityGateway) noteToolStarted(ctx context.Context, cr capabilityRun, tool string, args []byte) (callID string) {
	started := runEvent{CallID: uuid.NewString(), Tool: tool, ApprovalID: runToolApproval(ctx)}
	var content RunEventContent
	if cr.caps.RecordContent {
		content.Input = agentcontent.Text(string(args))
	}
	appendRunEvent(ctx, g.Store, cr.run, api.AgentRunEventToolStarted, started, content)
	return started.CallID
}

func (g *CapabilityGateway) noteToolFinished(ctx context.Context, cr capabilityRun, tool, callID, status, result string, tookMillis int64) {
	var content RunEventContent
	if cr.caps.RecordContent {
		content.Output = agentcontent.Text(result)
	}
	appendRunEvent(ctx, g.Store, cr.run, api.AgentRunEventToolFinished,
		runEvent{CallID: callID, Tool: tool, Status: status, DurationMillis: &tookMillis}, content)
}

type agentRunStepKey struct{}

// agentRunStep is a numbered model call and when guest-init began to hold it
// for its checkpoint, on this host's clock.
type agentRunStep struct {
	number int32
	began  time.Time
}

// agentRunStepHeldMax bounds how long a guest may say it held a call.
const agentRunStepHeldMax = time.Minute

// takeAgentRunStep moves the step header of an agent run's model call,
// "NUMBER;MILLISECONDS HELD", to the request's context, so no provider sees it.
// An older guest sends the number alone: its step has no time.
func takeAgentRunStep(r *http.Request) *http.Request {
	raw, held, _ := strings.Cut(r.Header.Get(api.AgentRunStepHeader), ";")
	r.Header.Del(api.AgentRunStepHeader)
	number, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || number < 1 {
		return r
	}
	step := agentRunStep{number: int32(number)}
	if ms, err := strconv.ParseInt(held, 10, 32); err == nil && ms >= 0 {
		step.began = time.Now().Add(-min(time.Duration(ms)*time.Millisecond, agentRunStepHeldMax))
	}
	return r.WithContext(context.WithValue(r.Context(), agentRunStepKey{}, step))
}

// agentRunStepOf returns the call's number and how long ago its checkpoint
// began, at least 1 ms. Both are 0 for a run without checkpoints, and the time
// alone when the guest did not say.
func agentRunStepOf(ctx context.Context) (number int32, ms int64) {
	step, ok := ctx.Value(agentRunStepKey{}).(agentRunStep)
	if !ok || step.began.IsZero() {
		return step.number, 0
	}
	return step.number, max(time.Since(step.began).Milliseconds(), 1)
}

// noteModelCall records a run's settled model call at the cost its spend cap
// was charged. The call's content is kept only when the run's version records
// it. cached: the response cache answered.
func (h *Handler) noteModelCall(ctx context.Context, integration Integration, started time.Time, settled settledAIUsage, cost int64, cached bool) {
	run, ok := relayAgentRunFromContext(ctx)
	if !ok {
		return
	}
	usage := settled.usage
	// The provider names the model, so the name is bounded and made storable.
	model := strings.ReplaceAll(strings.ToValidUTF8(usage.Model, ""), "\x00", "")
	event := modelCallEvent{Provider: string(integration.AIProvider), Model: safetext.Truncate(model, runEventModelMax),
		Outcome: string(settled.outcome), InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens, CostMillicents: max(cost, 0),
		FirstByteMillis: settled.timeToFirstByte.Milliseconds(), CachedInputTokens: usage.CachedInputTokens, Cached: cached,
		ToolCalls: settled.runToolCalls}
	event.Step, event.StepMillis = agentRunStepOf(ctx)
	if !started.IsZero() {
		event.DurationMillis = max(time.Since(started).Milliseconds(), 0)
	}
	event.Thread, event.ToolResults = runRequestSteps(run.RunID, settled.runRequest)
	if loop, found := findRunLoop(settled.runRequest); found {
		event.Loop = &modelCallLoop{Repeats: loop.Repeats, Calls: loop.Calls}
	}
	appendRunEvent(ctx, h.AgentRunSpend, run, api.AgentRunEventModelCall, event, settled.runCapture.content())
}

// AppendRunEvent adds one event to the run's timeline; a full timeline counts
// it instead. The database keeps content only for a version that opted in and
// within the run's and the account's limits.
func (a *PostgresAgentRuns) AppendRunEvent(ctx context.Context, accountID, runID, eventType string, data []byte, content RunEventContent) error {
	var err error
	if content == (RunEventContent{}) {
		_, err = a.pool.Exec(ctx, `SELECT append_agent_run_event($1::uuid, $2::uuid, $3, $4::jsonb, $5)`,
			runID, accountID, eventType, string(data), int64(api.AgentRunTimelineEventsMax))
	} else {
		plans, days := agentcontent.DayLimits()
		_, err = a.pool.Exec(ctx, `
			SELECT append_agent_run_event_content($1::uuid, $2::uuid, $3, $4::jsonb, $5, nullif($6::text, ''), $7, nullif($8::text, ''), $9,
			       $10, coalesce(($11::bigint[])[array_position($12::text[], plan)], 0))
			  FROM accounts WHERE id = $2::uuid`,
			runID, accountID, eventType, string(data), int64(api.AgentRunTimelineEventsMax), content.Input.Text, content.Input.Truncated,
			content.Output.Text, content.Output.Truncated, int64(api.AgentRunContentRunMaxBytes), days, plans)
	}
	if err != nil {
		return fmt.Errorf("append agent run event: %w", err)
	}
	return nil
}

var _ AgentRunTimeline = (*PostgresAgentRuns)(nil)
