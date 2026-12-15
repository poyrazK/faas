package api

import (
	"context"
	"net/http"
	"net/url"
)

type ProductionReplayComparisonRequest struct {
	ProductionReplayRequest
	BaselineDeploymentID string `json:"baseline_deployment_id"`
}

type ProductionReplayComparison struct {
	ID                 string           `json:"comparison_id"`
	App                string           `json:"app"`
	PromotionAttemptID string           `json:"promotion_attempt_id"`
	Status             string           `json:"status"`
	FixtureSHA256      string           `json:"fixture_sha256"`
	Baseline           ProductionReplay `json:"baseline"`
	Candidate          ProductionReplay `json:"candidate"`
	ReleaseDiffPath    string           `json:"release_diff_path"`
	ReleaseDiffCommand string           `json:"release_diff_command"`
}

// ReproducesRegression reports whether both isolated GETs returned evidence
// usable for local repair.
func (c ProductionReplayComparison) ReproducesRegression() bool {
	return c.Status == "compared" && c.Baseline.Status == "replayed" && c.Candidate.Status == "replayed" &&
		c.Baseline.HTTPStatus >= 200 && c.Baseline.HTTPStatus < 300 &&
		c.Candidate.HTTPStatus >= 500 && c.Candidate.HTTPStatus <= 599 &&
		c.Baseline.Method == http.MethodGet && c.Candidate.Method == http.MethodGet &&
		c.Baseline.Path == c.Candidate.Path && ValidProbePath(c.Candidate.Path)
}

func (c *Client) StartProductionReplayComparison(ctx context.Context, app, attempt, id string, req ProductionReplayComparisonRequest) (ProductionReplayComparison, error) {
	var out ProductionReplayComparison
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPut, productionReplayComparisonPath(app, attempt, id), req, &out)
	return out, err
}

func (c *Client) GetProductionReplayComparison(ctx context.Context, app, attempt, id string) (ProductionReplayComparison, error) {
	var out ProductionReplayComparison
	err := c.doWithoutIdempotencyKey(ctx, http.MethodGet, productionReplayComparisonPath(app, attempt, id), nil, &out)
	return out, err
}

func productionReplayComparisonPath(app, attempt, id string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/deployment-promotions/" + url.PathEscape(attempt) + "/replay-comparisons/" + url.PathEscape(id)
}
