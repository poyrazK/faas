// Package agenttraces serves traces of agents that run outside Gregale
// (ADR-20261228150000): their OpenTelemetry intake, and reading them.
package agenttraces

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttrace/estimate"
	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Store holds the traces; *agentstore.Store implements it.
type Store interface {
	ExternalTraceAccount(ctx context.Context, accountID string) (agentstore.ExternalTraceAccount, error)
	SetExternalTraceContent(ctx context.Context, accountID string, record bool) error
	AddExternalSpans(ctx context.Context, accountID string, spans []intake.Span, limits agentstore.ExternalTraceLimits) (agentstore.ExternalTraceResult, error)
	ExternalTraces(ctx context.Context, accountID string, f agentstore.ExternalTraceFilter) ([]agentstore.ExternalTrace, error)
	ExternalTrace(ctx context.Context, accountID, traceID string) (agentstore.ExternalTrace, []agentstore.ExternalSpan, error)
	ExternalSpanContent(ctx context.Context, accountID, traceID, spanID string) (agentstore.ExternalSpanContent, error)
	DeleteExternalTrace(ctx context.Context, accountID, traceID string) error
	PutExternalScore(ctx context.Context, accountID, traceID string, in agentstore.Score) (agentstore.Score, error)
	ExternalScores(ctx context.Context, accountID, traceID string) ([]agentstore.Score, error)
	DeleteExternalScore(ctx context.Context, accountID, traceID, name string, rater *string) error
	ExternalScorings(ctx context.Context, accountID string) ([]agentstore.ExternalScoring, int, error)
	PutExternalScoring(ctx context.Context, accountID string, in agentstore.ExternalScoring) error
	DeleteExternalScoring(ctx context.Context, accountID, agent string) error
	GradingIntegration(ctx context.Context, accountID, nameOrID string) (string, error)
	ExternalDailyStats(ctx context.Context, accountID, agent string, since time.Time) ([]api.AgentDayStats, error)
	ExternalTraceStats(ctx context.Context, accountID, agent string, since time.Time) ([]api.AgentTraceStats, error)
}

// Handler serves /v1/agent-traces.
type Handler struct {
	Store Store
	// Enabled says whether the feature is released to an account.
	Enabled func(acct state.Account) bool
	// ScoresEnabled and ScoringEnabled say whether an account may score its
	// traces, and have a model do it. Nil is no.
	ScoresEnabled, ScoringEnabled func(acct state.Account) bool
	Audit                         func(ctx context.Context, action, accountID string, fields map[string]any)
	// Failed logs an error and returns the problem to answer with.
	Failed func(ctx context.Context, operation string, err error) *api.Problem
	Now    func() time.Time // nil is time.Now

	exports exports
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handler) enabled(w http.ResponseWriter, acct state.Account) bool {
	if h.Store != nil && h.Enabled != nil && h.Enabled(acct) {
		return true
	}
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "traces of agents that run elsewhere are not available for this account yet"))
	return false
}

func (h *Handler) failed(w http.ResponseWriter, r *http.Request, operation string, err error) {
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such trace, or it is no longer kept"))
		return
	}
	if errors.Is(err, agentstore.ErrSearchTooSlow) {
		api.WriteProblem(w, api.ErrAgentSearchTooSlow())
		return
	}
	api.WriteProblem(w, h.Failed(r.Context(), operation, err))
}

func planLimits(plan api.Plan) agentstore.ExternalTraceLimits {
	i := plan.PlanIndex()
	return agentstore.ExternalTraceLimits{Spans: api.AgentTraceSpansPerMonth[i], ContentBytes: api.AgentTraceContentMonthMaxBytes[i]}
}

// monthEnd is when the month's counters start again.
func monthEnd(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
}

// List handles GET /v1/agent-traces.
func (h *Handler) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	f, prob := filter(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limit := f.Limit
	f.Limit++ // one more says whether there is a next page
	traces, err := h.Store.ExternalTraces(r.Context(), acct.ID, f)
	if err != nil {
		h.failed(w, r, "list traces", err)
		return
	}
	out := api.AgentTraceList{Items: make([]api.AgentTrace, 0, len(traces))}
	if len(traces) > limit {
		traces = traces[:limit]
		out.NextBefore = traces[limit-1].ID
	}
	for _, t := range traces {
		out.Items = append(out.Items, traceJSON(t))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func filter(r *http.Request) (agentstore.ExternalTraceFilter, *api.Problem) {
	q := r.URL.Query()
	f := agentstore.ExternalTraceFilter{Agent: q.Get("agent"), Conversation: q.Get("conversation"), Limit: api.AgentListPageMax}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AgentListPageMax {
			return f, api.ErrValidation(fmt.Sprintf("limit must be between 1 and %d", api.AgentListPageMax))
		}
		f.Limit = n
	}
	if raw := q.Get("failed"); raw != "" {
		failed, err := strconv.ParseBool(raw)
		if err != nil {
			return f, api.ErrValidation("failed must be true or false")
		}
		f.Failed = &failed
	}
	var prob *api.Problem
	if f.AgentSearch, prob = api.ParseAgentSearch(q); prob != nil {
		return f, prob
	}
	if raw := q.Get("before"); raw != "" {
		id, ok := intake.ParseID(raw)
		if !ok {
			return f, api.ErrValidation("before must be a trace ID")
		}
		f.Before = id
	}
	return f, nil
}

func traceJSON(t agentstore.ExternalTrace) api.AgentTrace {
	out := api.AgentTrace{ID: t.ID, Agent: t.Agent, Name: t.Name, Conversation: t.Conversation, Failed: t.Failed, StartedAt: t.StartedAt, EndedAt: t.EndedAt,
		SpanCount: t.Spans, ModelCalls: t.ModelCalls, ToolCalls: t.ToolCalls, Errors: t.Errors, InputTokens: t.InputTokens, OutputTokens: t.OutputTokens,
		EstimatedCostMillicents: estimate.Millicents(t.CostMicros), UnpricedModelCalls: t.UnpricedCalls}
	if t.Loop.Repeats > 0 {
		out.Loop = &api.AgentTraceLoop{Tool: t.Loop.Tool, Repeats: t.Loop.Repeats, Calls: t.Loop.Calls}
	}
	return out
}

// trace reads the request's trace ID, and answers when it is none.
func trace(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, ok := intake.ParseID(r.PathValue("trace"))
	if !ok {
		api.WriteProblem(w, api.ErrValidation("a trace ID is 32 hexadecimal digits"))
	}
	return id, ok
}

// Get handles GET /v1/agent-traces/{trace}.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	id, ok := trace(w, r)
	if !ok {
		return
	}
	t, spans, err := h.Store.ExternalTrace(r.Context(), acct.ID, id)
	if err != nil {
		h.failed(w, r, "read trace", err)
		return
	}
	out := api.AgentTraceDetail{AgentTrace: traceJSON(t), Spans: make([]api.AgentTraceSpan, 0, len(spans))}
	for _, s := range spans {
		var cost *int64
		if s.CostMicros != nil {
			millicents := estimate.Millicents(*s.CostMicros)
			cost = &millicents
		}
		out.Spans = append(out.Spans, api.AgentTraceSpan{ID: s.ID, ParentID: s.ParentID, Name: s.Name, Kind: s.Kind, Agent: s.Agent, Provider: s.Provider, Model: s.Model,
			Tool: s.Tool, Failed: s.Failed, ErrorType: s.ErrorType, StartedAt: s.Start, EndedAt: s.End, InputTokens: s.InputTokens, OutputTokens: s.OutputTokens,
			CachedInputTokens: s.CachedTokens, HasContent: s.HasContent, EstimatedCostMillicents: cost})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

var spanID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// GetContent handles GET /v1/agent-traces/{trace}/spans/{span}/content.
func (h *Handler) GetContent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	id, ok := trace(w, r)
	if !ok {
		return
	}
	span := r.PathValue("span")
	if !spanID.MatchString(span) {
		api.WriteProblem(w, api.ErrValidation("a span ID is 16 lowercase hexadecimal digits"))
		return
	}
	c, err := h.Store.ExternalSpanContent(r.Context(), acct.ID, id, span)
	if err != nil {
		h.failed(w, r, "read span content", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentTraceSpanContent{Input: c.Input, InputTruncated: c.InputTruncated, Output: c.Output, OutputTruncated: c.OutputTruncated,
		Error: c.Error, ExpiresAt: c.RecordedAt.AddDate(0, 0, api.AgentRunContentRetentionDays)})
}

// Delete handles DELETE /v1/agent-traces/{trace}.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	id, ok := trace(w, r)
	if !ok {
		return
	}
	if err := h.Store.DeleteExternalTrace(r.Context(), acct.ID, id); err != nil {
		h.failed(w, r, "delete trace", err)
		return
	}
	h.Audit(r.Context(), "agent_trace.deleted", acct.ID, map[string]any{"trace_id": id})
	w.WriteHeader(http.StatusNoContent)
}

// Stats handles GET /v1/agent-trace-stats.
func (h *Handler) Stats(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	days := api.AgentStatsDaysDefault
	if raw := r.URL.Query().Get("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AgentStatsDaysMax {
			api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("days must be between 1 and %d", api.AgentStatsDaysMax)))
			return
		}
		days = n
	}
	since := h.now().UTC().AddDate(0, 0, -days)
	agent := r.URL.Query().Get("agent")
	stats, err := h.Store.ExternalTraceStats(r.Context(), acct.ID, agent, since)
	if err != nil {
		h.failed(w, r, "sum traces", err)
		return
	}
	out := api.AgentTraceStatsList{Since: since, Items: stats}
	if agent != "" {
		if out.Daily, err = h.Store.ExternalDailyStats(r.Context(), acct.ID, agent, since); err != nil {
			h.failed(w, r, "sum traces by day", err)
			return
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetSettings handles GET /v1/agent-trace-settings.
func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h.enabled(w, acct) {
		h.settings(w, r, acct)
	}
}

func (h *Handler) settings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	a, err := h.Store.ExternalTraceAccount(r.Context(), acct.ID)
	if err != nil {
		h.failed(w, r, "read trace account", err)
		return
	}
	limits := planLimits(acct.Plan)
	httpkit.WriteJSON(w, http.StatusOK, api.AgentTraceSettings{RecordContent: a.RecordContent, Spans: a.Spans, SpansLimit: limits.Spans, RefusedSpans: a.RefusedSpans,
		ContentBytes: a.ContentBytes, ContentMaxBytes: limits.ContentBytes, ResetsAt: monthEnd(h.now())})
}

// UpdateSettings handles PATCH /v1/agent-trace-settings.
func (h *Handler) UpdateSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.enabled(w, acct) {
		return
	}
	var in api.UpdateAgentTraceSettingsRequest
	if !httpkit.DecodeJSONLimit(w, r, &in, api.AgentRequestMaxBytes) {
		return
	}
	if in.RecordContent == nil {
		api.WriteProblem(w, api.ErrValidation("give record_content, true or false"))
		return
	}
	if err := h.Store.SetExternalTraceContent(r.Context(), acct.ID, *in.RecordContent); err != nil {
		h.failed(w, r, "set trace content", err)
		return
	}
	h.Audit(r.Context(), "agent_trace.settings_updated", acct.ID, map[string]any{"record_content": *in.RecordContent})
	h.settings(w, r, acct)
}
