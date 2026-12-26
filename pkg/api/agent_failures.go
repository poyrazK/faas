package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// ExplainAgentFailureRequest starts an explanation of one failure group.
type ExplainAgentFailureRequest struct {
	// IntegrationID names the customer's OpenAI or Anthropic AI integration.
	// It may be omitted when the account has exactly one.
	IntegrationID string `json:"integration_id,omitempty"`
}

// AgentFailureExplanation is one agent run that explained, or is explaining,
// a failure group (ADR-20261224201600 §3). ID is the agent run's ID, and
// State is one of the IssueExplanation states.
type AgentFailureExplanation struct {
	ID          string     `json:"id"`
	GroupID     string     `json:"group_id"`
	State       string     `json:"state"`
	RequestedAt time.Time  `json:"requested_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	// UntrustedSamples: a sample run read content an outsider may have
	// written, which can have shaped the answer.
	UntrustedSamples bool `json:"untrusted_samples"`
	// MetadataOnly: no sample had recorded content, so the answer rests on
	// outcomes, tool names and the prompt.
	MetadataOnly         bool  `json:"metadata_only"`
	ModelSpendMillicents int64 `json:"model_spend_millicents"`
	// Answer is set once the run succeeded. A model wrote it: check it
	// before acting on it. Nothing applies it.
	Answer  *AgentFailureAnswer `json:"answer,omitempty"`
	Failure *AgentRunOutcome    `json:"failure,omitempty"`
}

// AgentFailureAnswer is the validated answer.
type AgentFailureAnswer struct {
	Summary    string                 `json:"summary"`
	Cause      string                 `json:"cause"`
	Evidence   []AgentFailureEvidence `json:"evidence"`
	Confidence string                 `json:"confidence"`
	// SuggestedPrompt is a whole prompt template to review, set only when
	// the model found that the prompt can fix the failure.
	SuggestedPrompt string   `json:"suggested_prompt,omitempty"`
	NextSteps       []string `json:"next_steps"`
	Unknowns        []string `json:"unknowns"`
}

// AgentFailureEvidence is one fact the answer rests on; Reference names a run
// and event of the group, or the prompt.
type AgentFailureEvidence struct {
	Reference string `json:"reference"`
	Detail    string `json:"detail"`
}

// AgentFailureExplanationList is a group's newest explanations.
type AgentFailureExplanationList struct {
	Items []AgentFailureExplanation `json:"items"`
}

func agentFailuresPath(agent string) string {
	return "/v1/agents/" + url.PathEscape(agent) + "/failures"
}

// ListAgentFailures reads an agent's failed runs of the last days, grouped by
// how they failed (ADR-20261224201600); 0 days is the server's default.
func (c *Client) ListAgentFailures(ctx context.Context, agent string, days int) (AgentRunFailures, error) {
	path := agentFailuresPath(agent)
	if days != 0 {
		path += "?days=" + strconv.Itoa(days)
	}
	var out AgentRunFailures
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ExplainAgentFailure starts an agent run that explains a failure group, or
// returns the one already running for it.
func (c *Client) ExplainAgentFailure(ctx context.Context, agent, group string, req ExplainAgentFailureRequest) (AgentFailureExplanation, error) {
	var out AgentFailureExplanation
	return out, c.do(ctx, "POST", agentFailuresPath(agent)+"/"+url.PathEscape(group)+"/explanations", req, &out)
}

// ListAgentFailureExplanations lists a group's newest explanations.
func (c *Client) ListAgentFailureExplanations(ctx context.Context, agent, group string) (AgentFailureExplanationList, error) {
	var out AgentFailureExplanationList
	return out, c.do(ctx, "GET", agentFailuresPath(agent)+"/"+url.PathEscape(group)+"/explanations", nil, &out)
}
