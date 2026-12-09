package api

import "time"

// ReleaseEvidence connects the selected deployment's checks to a separate
// snapshot of current production traffic.
type ReleaseEvidence struct {
	App                   string                        `json:"app"`
	AppID                 string                        `json:"app_id"`
	ApprovalState         string                        `json:"approval_state,omitempty"`
	Staging               *ReleaseStagingEvidence       `json:"staging,omitempty"`
	ComparisonRepair      *ReleaseComparisonEvidence    `json:"comparison_repair,omitempty"`
	CurrentTraffic        *ReleaseTrafficSnapshot       `json:"current_traffic,omitempty"`
	Promotion             *ReleasePromotionEvidence     `json:"promotion,omitempty"`
	Automation            *ReleaseAutomation            `json:"automation,omitempty"`
	GitHubProductionCheck *ReleaseGitHubProductionCheck `json:"github_production_check,omitempty"`
	NextAction            *ReleaseNextAction            `json:"next_action,omitempty"`
}

// ReleaseComparisonEvidence projects an accepted comparison repair against the
// selected release and the production traffic observed by the reader.
type ReleaseComparisonEvidence struct {
	ComparisonID         string                        `json:"comparison_id"`
	SavedPreview         bool                          `json:"saved_preview,omitempty"`
	PreviewComparisonURL string                        `json:"preview_comparison_url,omitempty"`
	Path                 string                        `json:"path"`
	Status               string                        `json:"status"`
	Message              string                        `json:"message"`
	Rollout              *ComparisonRepairRollout      `json:"rollout,omitempty"`
	Verification         *PromotionServingVerification `json:"verification,omitempty"`
}

type ReleaseStagingEvidence struct {
	Path          string                         `json:"path"`
	Status        string                         `json:"status"`
	HTTPStatus    int                            `json:"http_status,omitempty"`
	BrowserStatus string                         `json:"browser_status,omitempty"`
	FirstFailure  string                         `json:"first_failure,omitempty"`
	BrowserRunURL string                         `json:"browser_run_url,omitempty"`
	GitHubCheck   *GitHubReleaseCheckEvidence    `json:"github_check,omitempty"`
	CheckPolicy   *DeploymentCheckPolicyEvidence `json:"check_policy,omitempty"`
}

type ReleaseTrafficSnapshot struct {
	ObservedAt  time.Time                  `json:"observed_at"`
	Deployments []ReleaseTrafficDeployment `json:"deployments"`
}

type ReleaseTrafficDeployment struct {
	DeploymentID   string `json:"deployment_id"`
	TrafficPercent int    `json:"traffic_percent"`
}

type ReleasePromotionEvidence struct {
	AttemptID               string                         `json:"attempt_id"`
	AcceptedAt              time.Time                      `json:"accepted_at"`
	PredecessorDeploymentID string                         `json:"predecessor_deployment_id"`
	Verification            *PromotionServingVerifications `json:"verification,omitempty"`
	Rollback                *RollbackOperation             `json:"rollback,omitempty"`
}

func (e ReleasePromotionEvidence) RollbackVerificationPath(candidate string) string {
	return (DeploymentPromotionReceipt{DeploymentID: candidate, AcceptedAt: e.AcceptedAt,
		Scope: DefaultEnvScope, ServingVerification: e.Verification}).RollbackVerificationPath()
}

const (
	ReleaseActionOpenStagingCheck       = "open_staging_check"
	ReleaseActionReviewApproval         = "review_approval"
	ReleaseActionReviewPromotion        = "review_promotion"
	ReleaseActionResumeVerification     = "resume_production_verification"
	ReleaseActionReviewRollback         = "review_rollback"
	ReleaseActionVerifyPredecessor      = "verify_restored_predecessor"
	ReleaseActionFollowComparisonRepair = "follow_comparison_repair"
)

// ReleaseNextAction describes a review or check. Reading it has no side effects.
type ReleaseNextAction struct {
	Kind                        string `json:"kind"`
	Message                     string `json:"message"`
	URL                         string `json:"url,omitempty"`
	TargetDeploymentID          string `json:"target_deployment_id,omitempty"`
	ExpectedCurrentDeploymentID string `json:"expected_current_deployment_id,omitempty"`
}
