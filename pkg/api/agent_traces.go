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
	// EstimatedCostMillicents is the model calls' public list price. What you
	// pay may differ. UnpricedModelCalls are not in it: their model is not in
	// the price list, or they reported no tokens.
	EstimatedCostMillicents int64 `json:"estimated_cost_millicents"`
	UnpricedModelCalls      int   `json:"unpriced_model_calls,omitempty"`
	// Loop is the trace's longest loop. Finding one needs recorded content.
	Loop *AgentTraceLoop `json:"loop,omitempty"`
}

// AgentTraceLoop says that an agent made the same Calls tool calls, the last
// one to Tool, Repeats times in a row with the same results.
type AgentTraceLoop struct {
	Tool    string `json:"tool"`
	Repeats int    `json:"repeats"`
	Calls   int    `json:"calls"`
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
	// EstimatedCostMillicents is a model call's list price, rounded up; absent
	// when it is not known.
	EstimatedCostMillicents *int64 `json:"estimated_cost_millicents,omitempty"`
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
	// EstimatedCostMillicents and UnpricedModelCalls are as AgentTrace has them.
	EstimatedCostMillicents int64 `json:"estimated_cost_millicents"`
	UnpricedModelCalls      int64 `json:"unpriced_model_calls,omitempty"`
	// Loops counts the traces with a loop.
	Loops  int                    `json:"loops"`
	Scores []AgentTraceScoreStats `json:"scores,omitempty"`
}

// AgentTraceScoreStats is the average score of a name over an agent's scored
// traces.
type AgentTraceScoreStats struct {
	Name    string  `json:"name"`
	Traces  int     `json:"traces"`
	Average float64 `json:"average"`
}

// AgentTraceStatsList is GET /v1/agent-trace-stats: the latest
// AgentStatsRunsMax traces since a time, by agent.
type AgentTraceStatsList struct {
	Since time.Time         `json:"since"`
	Items []AgentTraceStats `json:"items"`
	// Daily is an agent's traces by day, oldest first, when the request names
	// the agent.
	Daily []AgentDayStats `json:"daily,omitempty"`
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
	AgentSearch
	Before string
	Limit  int
}

func (q AgentTraceQuery) encode() string {
	v := url.Values{}
	for key, value := range map[string]string{"agent": q.Agent, "conversation": q.Conversation, "before": q.Before} {
		if value != "" {
			v.Set(key, value)
		}
	}
	q.AgentSearch.Query(v)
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

// GetAgentTraceDailyStats sums one agent's traces, also by day.
func (c *Client) GetAgentTraceDailyStats(ctx context.Context, agent string, days int) (AgentTraceStatsList, error) {
	q := url.Values{"agent": {agent}}
	if days > 0 {
		q.Set("days", strconv.Itoa(days))
	}
	var out AgentTraceStatsList
	return out, c.do(ctx, http.MethodGet, "/v1/agent-trace-stats?"+q.Encode(), nil, &out)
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

// Scores and grading of outside traces (ADR-20261228150000 amendment 1).

// AgentTraceScoring is how the traces of an outside agent are graded. An agent
// without a version has its settings by name. Scoring.Provider is not used:
// Integration names the AI gateway integration that the model runs on and is
// billed to.
type AgentTraceScoring struct {
	Agent         string       `json:"agent"`
	IntegrationID string       `json:"integration_id"`
	Integration   string       `json:"integration,omitempty"`
	Scoring       AgentScoring `json:"scoring"`
	UpdatedAt     time.Time    `json:"updated_at"`
	// SpentMillicents is what grading the agent spent this UTC month, and
	// Traces those queued in the last AgentScoringStatusDays, by outcome.
	SpentMillicents int64               `json:"spent_millicents"`
	Traces          []AgentGradingCount `json:"traces"`
	AgentGradeCheck
}

// AgentTraceScoringList is GET /v1/agent-trace-scoring. GradedToday counts the
// account's graded runs and traces of the UTC day, of DailyLimit.
type AgentTraceScoringList struct {
	Items       []AgentTraceScoring `json:"items"`
	GradedToday int                 `json:"graded_today"`
	DailyLimit  int                 `json:"daily_limit"`
}

// PutAgentTraceScoringRequest is PUT /v1/agent-trace-scoring. Integration is
// the ID or name of one of the account's AI integrations.
type PutAgentTraceScoringRequest struct {
	Agent       string       `json:"agent"`
	Integration string       `json:"integration"`
	Scoring     AgentScoring `json:"scoring"`
}

func agentTraceScoresPath(id string) string {
	return "/v1/agent-traces/" + url.PathEscape(id) + "/scores"
}

// PutAgentTraceScore sets a score of a trace.
func (c *Client) PutAgentTraceScore(ctx context.Context, id, name string, req PutAgentRunScoreRequest) (AgentRunScore, error) {
	var out AgentRunScore
	return out, c.do(ctx, http.MethodPut, agentTraceScoresPath(id)+"/"+url.PathEscape(name), req, &out)
}

// ListAgentTraceScores reads a trace's scores.
func (c *Client) ListAgentTraceScores(ctx context.Context, id string) (AgentRunScoreList, error) {
	var out AgentRunScoreList
	return out, c.do(ctx, http.MethodGet, agentTraceScoresPath(id), nil, &out)
}

// DeleteAgentTraceScore deletes a rater's score of a name, or every rater's
// when rater is nil.
func (c *Client) DeleteAgentTraceScore(ctx context.Context, id, name string, rater *string) error {
	path := agentTraceScoresPath(id) + "/" + url.PathEscape(name)
	if rater != nil {
		path += "?rater=" + url.QueryEscape(*rater)
	}
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

// ListAgentTraceScoring reads how the traces of outside agents are graded.
func (c *Client) ListAgentTraceScoring(ctx context.Context) (AgentTraceScoringList, error) {
	var out AgentTraceScoringList
	return out, c.do(ctx, http.MethodGet, "/v1/agent-trace-scoring", nil, &out)
}

// PutAgentTraceScoring sets how an outside agent's traces are graded.
func (c *Client) PutAgentTraceScoring(ctx context.Context, req PutAgentTraceScoringRequest) (AgentTraceScoringList, error) {
	var out AgentTraceScoringList
	return out, c.do(ctx, http.MethodPut, "/v1/agent-trace-scoring", req, &out)
}

// DeleteAgentTraceScoring stops grading an outside agent's traces.
func (c *Client) DeleteAgentTraceScoring(ctx context.Context, agent string) error {
	return c.do(ctx, http.MethodDelete, "/v1/agent-trace-scoring?agent="+url.QueryEscape(agent), nil, nil)
}
