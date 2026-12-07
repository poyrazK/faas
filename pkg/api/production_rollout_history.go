package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	ProductionRolloutHistoryDefaultLimit = 20
	ProductionRolloutHistoryMaxLimit     = 100
)

type ProductionRolloutHistoryOptions struct {
	Status    string
	AttemptID string
	Before    string
	Limit     int
}

type ProductionRolloutHistoryEntry struct {
	ProductionRolloutOutcome
	AttemptPath   string                          `json:"attempt_path"`
	Investigation *ProductionRolloutInvestigation `json:"investigation,omitempty"`
}

// InvestigationFailure selects the failed candidate response. For an abort,
// Verification belongs to the restored predecessor.
func (r ProductionRolloutHistoryEntry) InvestigationFailure() *PromotionServingVerification {
	var proof *PromotionServingVerification
	switch {
	case r.Status == ReleaseGitHubCheckFailed:
		proof = r.Verification
	case r.SavedPreview && r.Status == ReleaseGitHubCheckAborted:
		proof = r.CandidateFailure
	}
	if proof == nil || proof.HTTPStatus < 500 || proof.HTTPStatus > 599 {
		return nil
	}
	return proof
}

// SavedPreviewRepairFailure selects the failed candidate of a committed abort.
// The request ID remains useful as retained provenance after debugger expiry.
func (r ProductionRolloutHistoryEntry) SavedPreviewRepairFailure() *PromotionServingVerification {
	proof := r.CandidateFailure
	if !r.SavedPreview || r.Status != ReleaseGitHubCheckAborted || !ValidDeploymentAttemptID(r.PromotionAttemptID) ||
		proof == nil || proof.Status != PromotionServingFailed || proof.HTTPStatus < 500 || proof.HTTPStatus > 599 ||
		!ValidPromotionServingRequestID(proof.RequestID) || !proof.MatchesExpectedDeployment(r.DeploymentID) ||
		!proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) || !ValidProbePath(r.Path) ||
		proof.ProductionVerificationPath() != r.Path || proof.CheckedAt.IsZero() || proof.CheckedAt.After(r.FinishedAt) {
		return nil
	}
	return proof
}

type ProductionRolloutInvestigation struct {
	ID          string     `json:"id"`
	Status      string     `json:"status"`
	EnqueuedAt  time.Time  `json:"enqueued_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	RolloutInvestigationEvidence
}

type RolloutInvestigationEvidence struct {
	LastPassing *RolloutInvestigationPassing   `json:"last_passing,omitempty"`
	Telemetry   *RolloutInvestigationTelemetry `json:"telemetry,omitempty"`
}

type RolloutInvestigationPassing struct {
	DeploymentID string    `json:"deployment_id"`
	HTTPStatus   int       `json:"http_status"`
	CheckedAt    time.Time `json:"checked_at"`
	DiffPath     string    `json:"diff_path"`
}

type RolloutInvestigationTelemetry struct {
	Status        string     `json:"status"`
	LogCount      int        `json:"log_count"`
	SpanCount     int        `json:"span_count"`
	EvidencePath  string     `json:"evidence_path,omitempty"`
	DashboardPath string     `json:"dashboard_path,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
}

type ProductionRolloutHistory struct {
	App            string                          `json:"app"`
	AppID          string                          `json:"app_id"`
	Scope          string                          `json:"scope"`
	Items          []ProductionRolloutHistoryEntry `json:"items"`
	CurrentTraffic *ReleaseTrafficSnapshot         `json:"current_traffic,omitempty"`
	NextBefore     string                          `json:"next_before,omitempty"`
}

func ValidProductionRolloutOutcomeStatus(status string) bool {
	return status == ReleaseGitHubCheckVerified || status == ReleaseGitHubCheckFailed || status == ReleaseGitHubCheckAborted
}

func ProductionRolloutAttemptPath(app, attempt string) string {
	if !ValidAppSlug(app) || !ValidDeploymentAttemptID(attempt) {
		return ""
	}
	return "/dashboard/apps/" + url.PathEscape(app) + "?rollout_attempt=" + attempt + "#production-rollout-history"
}

func (c *Client) ListProductionRolloutOutcomes(ctx context.Context, app string, options ProductionRolloutHistoryOptions) (ProductionRolloutHistory, error) {
	var out ProductionRolloutHistory
	query := make(url.Values)
	if options.Status != "" {
		query.Set("status", options.Status)
	}
	if options.AttemptID != "" {
		query.Set("attempt_id", options.AttemptID)
	}
	if options.Before != "" {
		query.Set("before", options.Before)
	}
	if options.Limit != 0 {
		query.Set("limit", strconv.Itoa(options.Limit))
	}
	path := "/v1/apps/" + url.PathEscape(app) + "/rollouts/history"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
