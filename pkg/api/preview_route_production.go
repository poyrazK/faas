package api

import (
	"context"
	"errors"
	"net/http"
	"time"
)

const (
	StagedPreviewRoutePending     = "pending"
	StagedPreviewRoutePassed      = "passed"
	StagedPreviewRouteFailed      = "failed"
	StagedPreviewRouteUnavailable = "unavailable"
)

// StagedPreviewRoute is retained status for the explicitly confirmed GET.
type StagedPreviewRoute struct {
	Status     string    `json:"status"`
	HTTPStatus int       `json:"http_status,omitempty"`
	CheckedAt  time.Time `json:"checked_at"`
}

type PreviewRouteProduction struct {
	PullRequestURL     string                      `json:"pull_request_url,omitempty"`
	MergeCommitSHA     string                      `json:"merge_commit_sha"`
	DeploymentID       string                      `json:"deployment_id,omitempty"`
	CanCheck           bool                        `json:"can_check"`
	CheckID            string                      `json:"check_id,omitempty"`
	Promotion          *DeploymentPromotionReceipt `json:"promotion,omitempty"`
	Rollback           *RollbackOperation          `json:"rollback,omitempty"`
	Check              *StagedPreviewRoute         `json:"check,omitempty"`
	PromotionReviewURL string                      `json:"promotion_review_url,omitempty"`
	SavedRollout       *SavedPreviewRollout        `json:"saved_rollout,omitempty"`
}

// StagedPreviewPromotion binds production verification to the reviewed route check.
type StagedPreviewPromotion struct {
	Rollout       string `json:"rollout,omitempty"`
	ComparisonURL string `json:"comparison_url"`
	CheckID       string `json:"check_id"`
	Path          string `json:"path"`
}

func (r StagedPreviewPromotion) Valid() bool {
	_, _, err := ParsePreviewRouteComparisonURL(r.ComparisonURL)
	return err == nil && ValidProductionReplayComparisonID(r.CheckID) && ValidPreviewReviewPath(r.Path) &&
		(r.Rollout == "" || r.Rollout == ReleaseAutomationBalanced)
}

// SavedPreviewRollout is the current state of a balanced rollout started
// from a retained preview route check.
type SavedPreviewRollout struct {
	Path           string                        `json:"path"`
	Status         string                        `json:"status"`
	Rollout        ComparisonRepairRollout       `json:"rollout"`
	CurrentTraffic *ReleaseTrafficSnapshot       `json:"current_traffic,omitempty"`
	Verification   *PromotionServingVerification `json:"verification,omitempty"`
}

type StagedPreviewRouteRequest struct {
	URL           string   `json:"url"`
	Path          string   `json:"path"`
	DeploymentID  string   `json:"deployment_id"`
	AllowedAppIDs []string `json:"allowed_app_ids,omitempty"`
}

func (r StagedPreviewRouteRequest) Validate() error {
	if _, _, err := ParsePreviewRouteComparisonURL(r.URL); err != nil {
		return err
	}
	if !ValidPreviewReviewPath(r.Path) || !ValidDeploymentResponseCheckID(r.DeploymentID) {
		return errors.New("confirm the original app-relative GET path without a query and the exact staged deployment ID")
	}
	return nil
}

func (p PreviewRouteComparison) StagedPromotion(path string) (StagedPreviewPromotion, error) {
	if !p.Recovered || p.Production == nil || p.Production.Check == nil ||
		p.Production.Check.Status != StagedPreviewRoutePassed || p.Production.PromotionReviewURL == "" {
		return StagedPreviewPromotion{}, ErrValidation("open a saved comparison with a passing check on the original staged release")
	}
	selection := StagedPreviewPromotion{ComparisonURL: p.ComparisonURL, CheckID: p.Production.CheckID, Path: path}
	if !selection.Valid() {
		return StagedPreviewPromotion{}, ErrValidation("confirm the original app-relative GET path without a query")
	}
	return selection, nil
}

func (c *Client) CheckStagedPreviewRoute(ctx context.Context, req StagedPreviewRouteRequest) (PreviewRouteComparison, error) {
	if err := req.Validate(); err != nil {
		return PreviewRouteComparison{}, err
	}
	host, lookup, _ := ParsePreviewRouteComparisonURL(req.URL)
	var out PreviewRouteComparison
	if err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, previewRouteComparisonPath+"/staged", req, &out); err != nil {
		return PreviewRouteComparison{}, err
	}
	if out.Production == nil || out.Production.DeploymentID != req.DeploymentID || out.Production.Check == nil ||
		out.After.PreviewRequestLookup != lookup.After || !out.matches(host, lookup.Before, lookup.After.DeploymentID, req.AllowedAppIDs) {
		return PreviewRouteComparison{}, errors.New("staged preview route check returned an invalid identity")
	}
	return out, nil
}
