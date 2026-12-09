package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const ActiveProductionRolloutIdle = "idle"

// ActiveProductionRollout finds a production comparison canary by app.
// Status is idle when there is no rollout or final GET to follow.
type ActiveProductionRollout struct {
	App                string                     `json:"app"`
	AppID              string                     `json:"app_id"`
	Scope              string                     `json:"scope"`
	Status             string                     `json:"status"`
	DeploymentID       string                     `json:"deployment_id,omitempty"`
	PromotionAttemptID string                     `json:"promotion_attempt_id,omitempty"`
	ReleasePath        string                     `json:"release_path,omitempty"`
	CurrentTraffic     *ReleaseTrafficSnapshot    `json:"current_traffic,omitempty"`
	Comparison         *ReleaseComparisonEvidence `json:"comparison,omitempty"`
	LastOutcome        *ProductionRolloutOutcome  `json:"last_outcome,omitempty"`
}

// ProductionRolloutOutcome preserves the recorded result even when traffic has moved on.
type ProductionRolloutOutcome struct {
	Status                  string                        `json:"status"`
	DeploymentID            string                        `json:"deployment_id"`
	PredecessorDeploymentID string                        `json:"predecessor_deployment_id"`
	PromotionAttemptID      string                        `json:"promotion_attempt_id"`
	ComparisonID            string                        `json:"comparison_id"`
	SavedPreview            bool                          `json:"saved_preview,omitempty"`
	PreviewComparisonURL    string                        `json:"preview_comparison_url,omitempty"`
	FinishedAt              time.Time                     `json:"finished_at"`
	Path                    string                        `json:"path"`
	ReleasePath             string                        `json:"release_path"`
	CandidateFailure        *PromotionServingVerification `json:"candidate_failure,omitempty"`
	Verification            *PromotionServingVerification `json:"verification,omitempty"`
	RollbackAvailable       bool                          `json:"rollback_available,omitempty"`
}

// InProgress includes the original GET check after the candidate reaches 100%.
func (r ActiveProductionRollout) InProgress() bool {
	return r.Status == ReleaseGitHubCheckRollingOut || r.Status == ReleaseGitHubCheckVerifying
}

func (c *Client) GetActiveProductionRollout(ctx context.Context, app string) (ActiveProductionRollout, error) {
	var out ActiveProductionRollout
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(app)+"/rollouts/active", nil, &out)
	return out, err
}
