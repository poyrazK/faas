package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Traces of agents that run outside Gregale (ADR-20261228150000).

// CodeAgentTraceQuota refuses the spans of new traces once the month's quota
// is used.
const CodeAgentTraceQuota = "agent_trace_quota"

// AgentTrace is one trace of an outside agent. ID is the OpenTelemetry trace
// ID. Failed means the trace's first step or an agent in it failed; Errors
// counts every failed step.
type AgentTrace struct {
	ID           string    `json:"id"`
	Agent        string    `json:"agent,omitempty"`
	Name         string    `json:"name,omitempty"`
	Conversation string    `json:"conversation,omitempty"`
	Failed       bool      `json:"failed"`
	StartedAt    time.Time `json:"started_at"`
	EndedAt      time.Time `json:"ended_at"`
	SpanCount    int       `json:"span_count"`
	ModelCalls   int       `json:"model_calls"`
	ToolCalls    int       `json:"tool_calls"`
	Errors       int       `json:"errors"`
	InputTokens  int64     `json:"input_tokens"`
	OutputTokens int64     `json:"output_tokens"`
}

// AgentTraceList is a page of traces, latest first.
type AgentTraceList struct {
	Items      []AgentTrace `json:"items"`
	NextBefore string       `json:"next_before,omitempty"`
}

// AgentTraceSpan is one step. Kind is agent, model, tool or step.
type AgentTraceSpan struct {
	ID                string    `json:"id"`
	ParentID          string    `json:"parent_id,omitempty"`
	Name              string    `json:"name"`
	Kind              string    `json:"kind"`
	Agent             string    `json:"agent,omitempty"`
	Provider          string    `json:"provider,omitempty"`
	Model             string    `json:"model,omitempty"`
	Tool              string    `json:"tool,omitempty"`
	Failed            bool      `json:"failed,omitempty"`
	ErrorType         string    `json:"error_type,omitempty"`
	StartedAt         time.Time `json:"started_at"`
	EndedAt           time.Time `json:"ended_at"`
	InputTokens       int64     `json:"input_tokens,omitempty"`
	OutputTokens      int64     `json:"output_tokens,omitempty"`
	CachedInputTokens int64     `json:"cached_input_tokens,omitempty"`
	HasContent        bool      `json:"has_content,omitempty"`
}

// AgentTraceDetail is a trace with its steps, by start.
type AgentTraceDetail struct {
	AgentTrace
	Spans []AgentTraceSpan `json:"spans"`
}

// AgentTraceSpanContent is what a step read and wrote, with credentials and
// personal data removed.
type AgentTraceSpanContent struct {
	Input           string    `json:"input,omitempty"`
	InputTruncated  bool      `json:"input_truncated,omitempty"`
	Output          string    `json:"output,omitempty"`
	OutputTruncated bool      `json:"output_truncated,omitempty"`
	Error           string    `json:"error,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
}

// AgentTraceSettings is an account's setting and its use of the UTC month.
type AgentTraceSettings struct {
	RecordContent   bool      `json:"record_content"`
	Spans           int64     `json:"spans"`
	SpansLimit      int64     `json:"spans_limit"`
	RefusedSpans    int64     `json:"refused_spans"`
	ContentBytes    int64     `json:"content_bytes"`
	ContentMaxBytes int64     `json:"content_max_bytes"`
	ResetsAt        time.Time `json:"resets_at"`
}

// UpdateAgentTraceSettingsRequest is PATCH /v1/agent-trace-settings.
type UpdateAgentTraceSettingsRequest struct {
	RecordContent *bool `json:"record_content"`
}

// AgentTraceStats sums an agent's traces.
type AgentTraceStats struct {
	Agent        string `json:"agent"`
	Traces       int    `json:"traces"`
	Failed       int    `json:"failed"`
	ModelCalls   int64  `json:"model_calls"`
	ToolCalls    int64  `json:"tool_calls"`
	Errors       int64  `json:"errors"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	P50MS        int64  `json:"p50_ms"`
	P95MS        int64  `json:"p95_ms"`
}

// AgentTraceStatsList is GET /v1/agent-trace-stats: the latest
// AgentStatsRunsMax traces since a time, by agent.
type AgentTraceStatsList struct {
	Since time.Time         `json:"since"`
	Items []AgentTraceStats `json:"items"`
}

// ErrAgentTraceQuota refuses an export of which every trace is new. It is not
// a 429, because an exporter would send the same spans again and again.
func ErrAgentTraceQuota(plan Plan, limit, observed int64, resets time.Time) *Problem {
	detail := fmt.Sprintf("The %s plan includes %d trace steps a month. New traces are refused until %s; traces already begun are still completed.",
		plan, limit, resets.Format(time.DateOnly))
	if limit == 0 {
		detail = fmt.Sprintf("The %s plan does not include traces of agents that run elsewhere.", plan)
	}
	return NewProblem(http.StatusForbidden, CodeAgentTraceQuota, "Trace quota used", detail).WithLimit(limit, observed).WithDocs(docsBase + "/plans")
}

// AgentTraceQuery filters a list of traces.
type AgentTraceQuery struct {
	Agent, Conversation string
	Failed              *bool
	Before              string
	Limit               int
}

func (q AgentTraceQuery) encode() string {
	v := url.Values{}
	for key, value := range map[string]string{"agent": q.Agent, "conversation": q.Conversation, "before": q.Before} {
		if value != "" {
			v.Set(key, value)
		}
	}
	if q.Failed != nil {
		v.Set("failed", strconv.FormatBool(*q.Failed))
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// ListAgentTraces lists traces of outside agents, latest first.
func (c *Client) ListAgentTraces(ctx context.Context, q AgentTraceQuery) (AgentTraceList, error) {
	var out AgentTraceList
	return out, c.do(ctx, http.MethodGet, "/v1/agent-traces"+q.encode(), nil, &out)
}

// GetAgentTrace reads a trace and its steps.
func (c *Client) GetAgentTrace(ctx context.Context, id string) (AgentTraceDetail, error) {
	var out AgentTraceDetail
	return out, c.do(ctx, http.MethodGet, "/v1/agent-traces/"+url.PathEscape(id), nil, &out)
}

// GetAgentTraceSpanContent reads what a step read and wrote.
func (c *Client) GetAgentTraceSpanContent(ctx context.Context, id, span string) (AgentTraceSpanContent, error) {
	var out AgentTraceSpanContent
	return out, c.do(ctx, http.MethodGet, "/v1/agent-traces/"+url.PathEscape(id)+"/spans/"+url.PathEscape(span)+"/content", nil, &out)
}

// DeleteAgentTrace deletes a trace.
func (c *Client) DeleteAgentTrace(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/agent-traces/"+url.PathEscape(id), nil, nil)
}

// GetAgentTraceStats sums the traces of the last days by agent; 0 days is the
// server's default.
func (c *Client) GetAgentTraceStats(ctx context.Context, days int) (AgentTraceStatsList, error) {
	path := "/v1/agent-trace-stats"
	if days > 0 {
		path += "?days=" + strconv.Itoa(days)
	}
	var out AgentTraceStatsList
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetAgentTraceSettings reads the account's setting and use of the month.
func (c *Client) GetAgentTraceSettings(ctx context.Context) (AgentTraceSettings, error) {
	var out AgentTraceSettings
	return out, c.do(ctx, http.MethodGet, "/v1/agent-trace-settings", nil, &out)
}

// UpdateAgentTraceSettings changes the account's setting.
func (c *Client) UpdateAgentTraceSettings(ctx context.Context, req UpdateAgentTraceSettingsRequest) (AgentTraceSettings, error) {
	var out AgentTraceSettings
	return out, c.do(ctx, http.MethodPatch, "/v1/agent-trace-settings", req, &out)
}
