package api

import (
	"context"
	"net/url"
	"time"
)

// Prompt fixes (ADR-20261227160000 §3): the prompt an explanation suggested,
// tested on past runs. A fix of an agent that an app manages becomes a draft
// pull request; one of an agent made through the API waits to be applied.

// States of a prompt fix.
const (
	AgentPromptFixTesting = "testing"
	AgentPromptFixOpening = "opening"
	// AgentPromptFixReady: the pull request is open, or the draft waits.
	AgentPromptFixReady = "ready"
	// AgentPromptFixRejected: the tests did not show that it helps.
	AgentPromptFixRejected = "rejected"
	AgentPromptFixFailed   = "failed"
	AgentPromptFixApplied  = "applied"
)

// Verdicts of one replayed run.
const (
	AgentPromptFixFixed      = "fixed"
	AgentPromptFixStillFails = "still_fails"
	AgentPromptFixSame       = "same"
	AgentPromptFixChanged    = "changed"
	AgentPromptFixWorse      = "worse"
	// AgentPromptFixNotJudged: the replay says nothing about the prompt, such
	// as one that a full disk or the spending cap ended.
	AgentPromptFixNotJudged = "not_judged"
)

// CreateAgentPromptFixRequest tests a suggested prompt.
type CreateAgentPromptFixRequest struct {
	// ExplanationID names the explanation; empty is the newest one of the
	// group that suggested a prompt.
	ExplanationID string `json:"explanation_id,omitempty"`
	// BudgetMillicents caps the model spend of all replays and of a second
	// try together; 0 is
	// AgentPromptFixBudgetDefaultMillicents.
	BudgetMillicents int64 `json:"budget_millicents,omitempty"`
}

// AgentPromptFix is a suggested prompt and how its tests went.
type AgentPromptFix struct {
	ID            string `json:"id"`
	Agent         string `json:"agent"`
	GroupID       string `json:"group_id"`
	ExplanationID string `json:"explanation_id"`
	BaseVersion   int    `json:"base_version"`
	State         string `json:"state"`
	Detail        string `json:"detail,omitempty"`
	// Prompt is the whole new prompt template. A model wrote it.
	Prompt string `json:"prompt"`
	// Attempt is the try that Prompt belongs to. When the tests speak against
	// the first prompt, a model reads how they went and may suggest a second.
	Attempt int `json:"attempt,omitempty"`
	// FirstPrompt is the one that did not help, once there is a second, and
	// RetryExplanationID the explanation that read its tests.
	FirstPrompt        string `json:"first_prompt,omitempty"`
	RetryExplanationID string `json:"retry_explanation_id,omitempty"`
	// UntrustedSamples: a run it was made from read content an outsider may
	// have written, which can have shaped it.
	UntrustedSamples     bool                       `json:"untrusted_samples"`
	BudgetMillicents     int64                      `json:"budget_millicents"`
	ModelSpendMillicents int64                      `json:"model_spend_millicents"`
	Replays              []AgentPromptFixReplay     `json:"replays"`
	PullRequest          *AgentPromptFixPullRequest `json:"pull_request,omitempty"`
	AppliedVersion       int                        `json:"applied_version,omitempty"`
	CreatedAt            time.Time                  `json:"created_at"`
	FinishedAt           *time.Time                 `json:"finished_at,omitempty"`
}

// AgentPromptFixReplay is one past run and its replay with the new prompt.
type AgentPromptFixReplay struct {
	RunID       string `json:"run_id"`
	State       string `json:"state"`
	ReplayRunID string `json:"replay_run_id,omitempty"`
	// Attempt is the try whose prompt the replay ran.
	Attempt int `json:"attempt,omitempty"`
	// Verdict is empty until the replay ended.
	Verdict string `json:"verdict,omitempty"`
	// Changes counts what differs between the two results.
	Changes int    `json:"changes,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// AgentPromptFixPullRequest is the draft pull request that holds the fix.
type AgentPromptFixPullRequest struct {
	Number int64  `json:"number"`
	URL    string `json:"url"`
}

// AgentPromptFixList is an agent's newest fixes.
type AgentPromptFixList struct {
	Items []AgentPromptFix `json:"items"`
}

func agentPromptFixesPath(agent string) string {
	return "/v1/agents/" + url.PathEscape(agent) + "/fixes"
}

// CreateAgentPromptFix tests the prompt that a group's explanation suggested
// on past runs. It returns the fix that the agent is testing, if there is one.
func (c *Client) CreateAgentPromptFix(ctx context.Context, agent, group string, req CreateAgentPromptFixRequest) (AgentPromptFix, error) {
	var out AgentPromptFix
	return out, c.do(ctx, "POST", agentFailuresPath(agent)+"/"+url.PathEscape(group)+"/fixes", req, &out)
}

// ListAgentPromptFixes lists an agent's newest fixes.
func (c *Client) ListAgentPromptFixes(ctx context.Context, agent string) (AgentPromptFixList, error) {
	var out AgentPromptFixList
	return out, c.do(ctx, "GET", agentPromptFixesPath(agent), nil, &out)
}

// GetAgentPromptFix reads one fix.
func (c *Client) GetAgentPromptFix(ctx context.Context, agent, id string) (AgentPromptFix, error) {
	var out AgentPromptFix
	return out, c.do(ctx, "GET", agentPromptFixesPath(agent)+"/"+url.PathEscape(id), nil, &out)
}

// ApplyAgentPromptFix makes a ready fix the agent's next version.
func (c *Client) ApplyAgentPromptFix(ctx context.Context, agent, id string) (AgentPromptFix, error) {
	var out AgentPromptFix
	return out, c.do(ctx, "POST", agentPromptFixesPath(agent)+"/"+url.PathEscape(id)+"/apply", struct{}{}, &out)
}
