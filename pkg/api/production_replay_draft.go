package api

import (
	"context"
	"net/http"
	"net/url"
)

type ProductionReplayDraftPlan struct {
	BaseBranch       string `json:"base_branch"`
	BaseCommit       string `json:"base_commit"`
	FixCommit        string `json:"fix_commit"`
	TestedSourceTree string `json:"tested_source_tree"`
	FixtureSHA256    string `json:"fixture_sha256"`
}

type ProductionReplayDraft struct {
	ComparisonID   string                     `json:"comparison_id"`
	Status         string                     `json:"status"`
	Plan           *ProductionReplayDraftPlan `json:"plan,omitempty"`
	PullRequestURL string                     `json:"pull_request_url,omitempty"`
	Preview        string                     `json:"preview,omitempty"`
	DeploymentID   string                     `json:"deployment_id,omitempty"`
	Production     *ProductionReplayRelease   `json:"production,omitempty"`
	Verification   *ProductionReplay          `json:"verification,omitempty"`
}

// ProductionReplayRelease follows the accepted merge of a verified comparison repair.
type ProductionReplayRelease struct {
	Status                     string                             `json:"status"`
	Path                       string                             `json:"path"`
	Target                     ProductionRepairVerificationTarget `json:"target"`
	Handoff                    PreviewProductionHandoff           `json:"handoff"`
	DeploymentID               string                             `json:"deployment_id,omitempty"`
	PromotionAttemptID         string                             `json:"promotion_attempt_id,omitempty"`
	Verification               *PromotionServingVerification      `json:"verification,omitempty"`
	RollbackTargetDeploymentID string                             `json:"rollback_target_deployment_id,omitempty"`
	Rollout                    *ComparisonRepairRollout           `json:"rollout,omitempty"`
	RollbackAvailable          bool                               `json:"rollback_available,omitempty"`
	Rollback                   *RollbackOperation                 `json:"rollback,omitempty"`
}

type ComparisonRepairRollout struct {
	Advances                []ComparisonCanaryAdvanceReceipt `json:"advances,omitempty"`
	Preset                  string                           `json:"preset"`
	Status                  string                           `json:"status"`
	Step                    int                              `json:"step"`
	TotalSteps              int                              `json:"total_steps"`
	TrafficPercent          int                              `json:"traffic_percent"`
	PredecessorDeploymentID string                           `json:"predecessor_deployment_id"`
	Abort                   *ComparisonCanaryAbortReceipt    `json:"abort,omitempty"`
	Check                   *ComparisonCanaryVerification    `json:"check,omitempty"`
	Health                  *ComparisonCanaryHealth          `json:"health,omitempty"`
}

// ComparisonCanaryHealth reports the latest recorded aggregate observation for
// the comparison's candidate and predecessor. Current traffic is read separately.
type ComparisonCanaryHealth struct {
	CandidateDeploymentID   string           `json:"candidate_deployment_id"`
	PredecessorDeploymentID string           `json:"predecessor_deployment_id"`
	Status                  string           `json:"status"`
	HoldRule                string           `json:"hold_rule,omitempty"`
	Observation             *RolloutDecision `json:"observation,omitempty"`
	ObservationAuditID      string           `json:"observation_audit_id,omitempty"`
	ObservedTrafficPercent  *float64         `json:"observed_traffic_percent,omitempty"`
	SampleStatus            string           `json:"sample_status,omitempty"`
}

const (
	ComparisonCanaryHealthPending    = "pending"
	ComparisonCanaryHealthCurrent    = "current"
	ComparisonCanaryHealthStale      = "stale"
	ComparisonCanaryHealthHistorical = "historical"
)

type ProductionReplayDraftCheck struct {
	DeploymentID string `json:"deployment_id"`
}

func ProductionReplayDraftBranch(comparisonID, commit string) string {
	return "gregale-repair/" + comparisonID + "-" + commit
}

func ProductionReplayDraftBody(comparisonID, tree string) string {
	return "Repairs replay comparison `" + comparisonID + "`.\n\nLocally verified Git tree `" + tree + "`."
}

func (c *Client) PrepareProductionReplayDraft(ctx context.Context, app, comparison string, plan ProductionReplayDraftPlan) error {
	return c.doWithoutIdempotencyKey(ctx, http.MethodPut, productionReplayDraftPath(app, comparison), plan, nil)
}

func (c *Client) GetProductionReplayDraft(ctx context.Context, app, comparison string) (ProductionReplayDraft, error) {
	var out ProductionReplayDraft
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, productionReplayDraftPath(app, comparison), nil, &out)
	return out, err
}

func (c *Client) VerifyProductionReplayDraft(ctx context.Context, app, comparison string, check ProductionReplayDraftCheck) (ProductionReplayDraft, error) {
	var out ProductionReplayDraft
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPut, productionReplayDraftPath(app, comparison)+"/verification", check, &out)
	return out, err
}

func productionReplayDraftPath(app, comparison string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/replay-comparisons/" + url.PathEscape(comparison) + "/draft"
}
