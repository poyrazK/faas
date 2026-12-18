package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const DefaultPostgresPromotionQueryAlertPreviewSince = "7d"
const PostgresPromotionQueryAlertPreviewLimit = 100

type PostgresPromotionQueryAlertPreviewOptions struct {
	Since                        string
	MinLatencyIncreasePercent    *int
	MinAddedExecutionMSPerMinute *int
}

func (o PostgresPromotionQueryAlertPreviewOptions) Validate() *Problem {
	if o.MinLatencyIncreasePercent == nil && o.MinAddedExecutionMSPerMinute == nil {
		return ErrValidation("provide min_latency_increase_percent or min_added_execution_ms_per_minute")
	}
	_, problem := DefaultPostgresPromotionQueryAlertThresholds().WithOverrides(o.MinLatencyIncreasePercent, o.MinAddedExecutionMSPerMinute)
	return problem
}

type PostgresPromotionQueryAlertPreview struct {
	EnvironmentID  string                                   `json:"environment_id"`
	BindingID      string                                   `json:"binding_id"`
	DatabaseID     string                                   `json:"database_id"`
	From           time.Time                                `json:"from"`
	Until          time.Time                                `json:"until"`
	BaselineSource string                                   `json:"baseline_source"`
	Baseline       PostgresPromotionQueryAlertThresholds    `json:"baseline"`
	Proposed       PostgresPromotionQueryAlertThresholds    `json:"proposed"`
	Counts         PostgresPromotionQueryAlertPreviewCounts `json:"counts"`
	Truncated      bool                                     `json:"truncated"`
	Items          []PostgresPromotionQueryAlertPreviewItem `json:"items"`
}

type PostgresPromotionQueryAlertPreviewCounts struct {
	Evaluated            int `json:"evaluated"`
	Comparable           int `json:"comparable"`
	InsufficientEvidence int `json:"insufficient_evidence"`
	BaselineEligible     int `json:"baseline_eligible"`
	ProposedEligible     int `json:"proposed_eligible"`
	NewlyEligible        int `json:"newly_eligible"`
	NoLongerEligible     int `json:"no_longer_eligible"`
}

type PostgresPromotionQueryAlertPreviewItem struct {
	PromotionID     string                              `json:"promotion_id"`
	CompletedAt     time.Time                           `json:"completed_at"`
	BaselineVerdict string                              `json:"baseline_verdict"`
	ProposedVerdict string                              `json:"proposed_verdict"`
	Change          string                              `json:"change"`
	ComparisonCode  string                              `json:"comparison_code,omitempty"`
	FollowUp        *PostgresPromotionQueryIncidentCall `json:"follow_up,omitempty"`
}

func (c *Client) PreviewPostgresPromotionQueryAlert(ctx context.Context, project, environment string, opts PostgresPromotionQueryAlertPreviewOptions) (PostgresPromotionQueryAlertPreview, error) {
	return c.previewPostgresPromotionQueryAlert(ctx, "/v1/projects", project, environment, opts)
}

func (c *Client) PreviewOrgPostgresPromotionQueryAlert(ctx context.Context, org, project, environment string, opts PostgresPromotionQueryAlertPreviewOptions) (PostgresPromotionQueryAlertPreview, error) {
	return c.previewPostgresPromotionQueryAlert(ctx, orgProjectPath(org), project, environment, opts)
}

func (c *Client) previewPostgresPromotionQueryAlert(ctx context.Context, prefix, project, environment string, opts PostgresPromotionQueryAlertPreviewOptions) (PostgresPromotionQueryAlertPreview, error) {
	var out PostgresPromotionQueryAlertPreview
	if problem := opts.Validate(); problem != nil {
		return out, problem
	}
	query := url.Values{}
	if opts.Since != "" {
		query.Set("since", opts.Since)
	}
	if opts.MinLatencyIncreasePercent != nil {
		query.Set("min_slowdown_percent", strconv.Itoa(*opts.MinLatencyIncreasePercent))
	}
	if opts.MinAddedExecutionMSPerMinute != nil {
		query.Set("min_added_ms_per_minute", strconv.Itoa(*opts.MinAddedExecutionMSPerMinute))
	}
	path := postgresPromotionQueryCapturePolicyPath(prefix, project, environment) + "/preview?" + query.Encode()
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
