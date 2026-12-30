package outbound

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

// AgentContextTurnRecorder stores one model call of a context run
// (ADR-20261218233807 §4–5). pkg/state/agentcontexts implements it.
type AgentContextTurnRecorder interface {
	RecordTurn(ctx context.Context, turn agentcontext.Turn) error
}

// agentContextTurnTimeout bounds the settle-path turn write; the response
// has already been sent.
const agentContextTurnTimeout = 2 * time.Second

// contextRunCall is the context run an AI call belongs to: its key and how
// it was named, and the request body to segment when the call settles.
type contextRunCall struct {
	key    string
	source string
	format agentcontext.Format
	body   []byte
	// injected is the context the gateway injected into the call, which
	// pins the run's resolution.
	injected *contextInjection
}

// contextRunCaller is what decides a call's context run: a hosted agent
// run or disposable Run is one automatically, keyed by its ID; any other
// caller names one with X-Gregale-Context-Run.
type contextRunCaller struct {
	agentRunID  string
	executionID string
}

// contextRunFor decides the call's context run. Only customer AI calls a
// segmenter can read are context-run calls, and only while the
// agent-contexts capability is on for the account; otherwise the header is
// ignored, as any X-Gregale header is never forwarded. A malformed key is
// refused, so a builder learns of a typo on the first call.
func (h *Handler) contextRunFor(w http.ResponseWriter, r *http.Request, integration Integration, plan *aiCallPlan,
	ai *aiRequest, caller contextRunCaller, injected *contextInjection) (*contextRunCall, bool) {
	header := strings.TrimSpace(r.Header.Get(api.AgentContextRunHeader))
	if header != "" && caller.agentRunID == "" && caller.executionID == "" && !agentcontext.ValidRunKey(header) {
		writeProblem(w, http.StatusBadRequest, "agent_context_run_invalid",
			"X-Gregale-Context-Run must be 1 to 128 letters, digits or . _ : @ + = | -", "")
		return nil, false
	}
	if h.AgentContextTurns == nil || h.AgentContextsEnabled == nil || integration.OwnerKind != IntegrationOwnerCustomer {
		return nil, true
	}
	format, ok := contextRunFormat(plan)
	if !ok {
		return nil, true
	}
	call := &contextRunCall{format: format, injected: injected}
	call.source, call.key = contextRunKey(r, caller)
	if call.key == "" {
		return nil, true
	}
	if !agentcontext.ValidRunKey(call.key) || !h.AgentContextsEnabled(integration.AccountID, integration.AccountPlan) {
		return nil, true
	}
	if ai != nil {
		call.body = ai.body
	}
	return call, true
}

// contextRunKey names a call's context run and how it was named: a hosted
// agent run or disposable Run by its ID, any other caller by
// X-Gregale-Context-Run. It is empty for a call that names no run.
func contextRunKey(r *http.Request, caller contextRunCaller) (source, key string) {
	switch {
	case caller.agentRunID != "":
		return api.AgentContextRunSourceAgentRun, agentcontext.HostedRunKey(api.AgentContextRunSourceAgentRun, caller.agentRunID)
	case caller.executionID != "":
		return api.AgentContextRunSourceExecution, agentcontext.HostedRunKey(api.AgentContextRunSourceExecution, caller.executionID)
	}
	if header := strings.TrimSpace(r.Header.Get(api.AgentContextRunHeader)); header != "" {
		return api.AgentContextRunSourceHeader, header
	}
	return "", ""
}

// contextRunFormat maps a planned AI call to the segmenter's wire format.
// Embeddings, media and batch calls are not turns of a conversation.
func contextRunFormat(plan *aiCallPlan) (agentcontext.Format, bool) {
	if plan == nil || !plan.endpoint.generation || plan.endpoint.embedding || plan.endpoint.batch || plan.endpoint.media != aiMediaNone {
		return agentcontext.FormatUnknown, false
	}
	switch plan.endpoint.format {
	case aiFormatOpenAI:
		return agentcontext.FormatOpenAI, true
	case aiFormatAnthropic, aiFormatBedrockInvoke:
		return agentcontext.FormatAnthropic, true
	case aiFormatGemini:
		return agentcontext.FormatGemini, true
	case aiFormatBedrockConverse:
		return agentcontext.FormatConverse, true
	}
	return agentcontext.FormatUnknown, false
}

// recordContextTurn writes a settled call as a turn of its context run. It
// runs in the settle path after the response, never in admission, and a
// failure only counts a metric: the call itself has already succeeded.
func (h *Handler) recordContextTurn(ctx context.Context, integration Integration, settlement aiSettlement,
	settled settledAIUsage, cost int64, metricIntegrationID string) {
	run := settlement.contextRun
	if run == nil || h.AgentContextTurns == nil || settled.outcome == AIUsageOutcomeError {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentContextTurnTimeout)
	defer cancel()
	if err := h.recordContextInject(writeCtx, integration, run); err != nil {
		h.Metrics.ObserveAIUsageRecord(metricIntegrationID, "context_turn_error")
	}
	segments := agentcontext.SegmentRequest(run.format, run.body)
	if run.injected != nil {
		agentcontext.MarkInjectedSegments(run.format, run.body, segments, run.injected.blocks())
	}
	usage := settled.usage
	turn := agentcontext.Turn{
		AccountID: integration.AccountID, RunKey: run.key, Source: run.source, IntegrationID: integration.ID,
		CallID: settlement.callID, Model: usage.Model, UsageKnown: settled.outcome == AIUsageOutcomeKnown,
		InputTokens: usage.InputTokens, CachedInputTokens: usage.CachedInputTokens, OutputTokens: usage.OutputTokens,
		CostMillicents: cost, Segments: segments,
		ContentKept: integration.AIRequestLogEnabled && settled.capture != nil,
	}
	if err := h.AgentContextTurns.RecordTurn(writeCtx, turn); err != nil {
		h.Metrics.ObserveAIUsageRecord(metricIntegrationID, "context_turn_error")
		if h.Log != nil {
			h.Log.Warn("outbound: record context turn", "integration_id", integration.ID, "err", err)
		}
	}
}
