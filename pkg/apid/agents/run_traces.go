package agents

import (
	"context"
	"net/http"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// callerTrace is the trace context a request carries, or nil without a valid
// one (ADR-20261222121500 amendment 6).
func callerTrace(ctx context.Context, h http.Header) *agentstore.TraceContext {
	// Without the span that apid itself serves the request in.
	ctx = trace.ContextWithSpanContext(ctx, trace.SpanContext{})
	sc := trace.SpanContextFromContext(propagation.TraceContext{}.Extract(ctx, propagation.HeaderCarrier(h)))
	if !sc.IsValid() {
		return nil
	}
	return &agentstore.TraceContext{TraceID: sc.TraceID().String(), SpanID: sc.SpanID().String()}
}

// RunsOfTrace returns an account's runs that belong to a trace.
func (h *Handler) RunsOfTrace(ctx context.Context, accountID, traceID string) ([]api.AccountTraceAgentRun, error) {
	runs, err := h.Store.RunsOfTrace(ctx, accountID, traceID, api.AccountTraceAgentRunsMax)
	if err != nil {
		return nil, err
	}
	out := make([]api.AccountTraceAgentRun, 0, len(runs))
	for _, r := range runs {
		relation := api.AccountTraceAgentRunOwn
		if r.Started {
			relation = api.AccountTraceAgentRunStarted
		}
		out = append(out, api.AccountTraceAgentRun{ID: r.ID, Agent: r.Agent, AgentVersion: r.Version, State: r.State, Relation: relation,
			QueuedAt: r.QueuedAt, FinishedAt: r.FinishedAt})
	}
	return out, nil
}
