package api

// SDK methods for the AI gateway's model comparisons, task studies, task
// canaries and development credentials (beta, ADR-20261223120000). Task and
// credential bodies stay raw JSON: their types belong to pkg/aitasks and
// pkg/aidev, which import the database driver.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// CompareOutboundAIModels queues a paired model comparison on an AI route.
func (c *Client) CompareOutboundAIModels(ctx context.Context, route string, in AIComparisonRequest) (AIComparison, error) {
	var out AIComparison
	return out, c.do(ctx, http.MethodPost, "/v1/outbound/ai-routes/"+url.PathEscape(route)+"/comparisons", in, &out)
}

// PreviewOutboundAIComparison estimates a comparison and returns the quote
// that approves it. It calls no provider and starts nothing.
func (c *Client) PreviewOutboundAIComparison(ctx context.Context, route string, in AIComparisonRequest) (AIComparison, error) {
	var out AIComparison
	return out, c.do(ctx, http.MethodPost, "/v1/outbound/ai-routes/"+url.PathEscape(route)+"/comparisons/preview", in, &out)
}

// GetOutboundAIComparison reads one model comparison on an AI route.
func (c *Client) GetOutboundAIComparison(ctx context.Context, route, comparison string) (AIComparison, error) {
	var out AIComparison
	return out, c.do(ctx, http.MethodGet, "/v1/outbound/ai-routes/"+url.PathEscape(route)+"/comparisons/"+url.PathEscape(comparison), nil, &out)
}

// GetAIDevelopment calls GET /v1/apps/{slug}/ai-development.
func (c *Client) GetAIDevelopment(ctx context.Context, slug string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/ai-development", nil, &out)
	return out, err
}

// IssueAIDevelopmentToken calls POST /v1/apps/{slug}/ai-development/tokens.
func (c *Client) IssueAIDevelopmentToken(ctx context.Context, slug string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/ai-development/tokens", body, &out)
	return out, err
}

// RevokeAIDevelopmentToken calls DELETE /v1/apps/{slug}/ai-development/tokens/{token}.
func (c *Client) RevokeAIDevelopmentToken(ctx context.Context, slug, token string) error {
	return c.do(ctx, http.MethodDelete, "/v1/apps/"+url.PathEscape(slug)+"/ai-development/tokens/"+url.PathEscape(token), nil, nil)
}

// ApproveAIDevelopmentSuite calls PUT /v1/apps/{slug}/ai-development/suites.
func (c *Client) ApproveAIDevelopmentSuite(ctx context.Context, slug string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(slug)+"/ai-development/suites", body, &out)
	return out, err
}

// VerifyAIDevelopmentSuite calls POST /v1/apps/{slug}/ai-development/checks.
func (c *Client) VerifyAIDevelopmentSuite(ctx context.Context, slug string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/ai-development/checks", body, &out)
	return out, err
}

// ListAITaskRollouts calls GET /v1/apps/{slug}/ai-rollouts.
func (c *Client) ListAITaskRollouts(ctx context.Context, slug string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/ai-rollouts", nil, &out)
	return out, err
}

// LaunchAITaskRollout calls POST /v1/apps/{slug}/ai-rollouts.
func (c *Client) LaunchAITaskRollout(ctx context.Context, slug string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/ai-rollouts", body, &out)
	return out, err
}

// PlanAITaskRollout calls POST /v1/apps/{slug}/ai-rollouts/plan.
func (c *Client) PlanAITaskRollout(ctx context.Context, slug string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/ai-rollouts/plan", body, &out)
	return out, err
}

// PrepareAIAgentTrial calls POST /v1/apps/{slug}/ai-rollouts/trials.
func (c *Client) PrepareAIAgentTrial(ctx context.Context, slug string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/ai-rollouts/trials", body, &out)
	return out, err
}

// GetAIAgentTrial calls GET /v1/apps/{slug}/ai-rollouts/trials/{trial}.
func (c *Client) GetAIAgentTrial(ctx context.Context, slug, trial string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/ai-rollouts/trials/"+url.PathEscape(trial), nil, &out)
	return out, err
}

// GetAITaskAgentPins calls POST /v1/apps/{slug}/ai-rollouts/agent-pins.
func (c *Client) GetAITaskAgentPins(ctx context.Context, slug string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/ai-rollouts/agent-pins", body, &out)
	return out, err
}

// ReviewAITaskRollout calls GET /v1/apps/{slug}/ai-rollouts/{rollout}.
func (c *Client) ReviewAITaskRollout(ctx context.Context, slug, rollout string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/ai-rollouts/"+url.PathEscape(rollout), nil, &out)
	return out, err
}

// DecideAITaskRollout calls POST /v1/apps/{slug}/ai-rollouts/{rollout}/decision.
func (c *Client) DecideAITaskRollout(ctx context.Context, slug, rollout string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/ai-rollouts/"+url.PathEscape(rollout)+"/decision", body, &out)
	return out, err
}

// ListAITaskStudies calls GET /v1/apps/{slug}/ai-task-studies.
func (c *Client) ListAITaskStudies(ctx context.Context, slug string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/ai-task-studies", nil, &out)
	return out, err
}

// CreateAITaskStudy calls POST /v1/apps/{slug}/ai-task-studies.
func (c *Client) CreateAITaskStudy(ctx context.Context, slug string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/ai-task-studies", body, &out)
	return out, err
}

// GetAITaskReport calls GET /v1/apps/{slug}/ai-task-studies/{study}.
func (c *Client) GetAITaskReport(ctx context.Context, slug, study string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/ai-task-studies/"+url.PathEscape(study), nil, &out)
	return out, err
}

// StartAITask calls PUT /v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}.
func (c *Client) StartAITask(ctx context.Context, slug, study, task string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(slug)+"/ai-task-studies/"+url.PathEscape(study)+"/tasks/"+url.PathEscape(task), nil, &out)
	return out, err
}

// ReportAITaskOutcome calls PUT /v1/apps/{slug}/ai-task-studies/{study}/tasks/{task}/outcome.
func (c *Client) ReportAITaskOutcome(ctx context.Context, slug, study, task string, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPut, "/v1/apps/"+url.PathEscape(slug)+"/ai-task-studies/"+url.PathEscape(study)+"/tasks/"+url.PathEscape(task)+"/outcome", body, &out)
	return out, err
}
