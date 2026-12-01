package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type RouteReleaseReviewOptions struct {
	Environment, Scope, Since, Until, BaselineDeployment string
}

type RouteReleaseReviewRow struct {
	Method           string              `json:"method"`
	Path             string              `json:"path"`
	ErrorRateDeltaPP *float64            `json:"error_rate_delta_pp,omitempty"`
	P95DeltaMS       *float64            `json:"p95_delta_ms,omitempty"`
	Verdict          RouteReleaseVerdict `json:"verdict"`
}

type RouteReleaseReview struct {
	AppID               string                  `json:"app_id"`
	Scope               string                  `json:"scope"`
	EnvironmentID       string                  `json:"environment_id,omitempty"`
	BaselineDeployment  string                  `json:"baseline_deployment_id,omitempty"`
	CandidateDeployment string                  `json:"candidate_deployment_id"`
	From                time.Time               `json:"from"`
	Until               time.Time               `json:"until"`
	Reason              string                  `json:"reason,omitempty"`
	Releases            []RouteTrafficRelease   `json:"releases"`
	Routes              []RouteReleaseReviewRow `json:"routes"`
}

func (c *Client) GetAppRouteReleaseReview(ctx context.Context, slug, deploymentID string, opts RouteReleaseReviewOptions) (RouteReleaseReview, error) {
	query := url.Values{}
	for name, value := range map[string]string{"environment": opts.Environment, "scope": opts.Scope, "since": opts.Since, "until": opts.Until, "baseline": opts.BaselineDeployment} {
		if value != "" {
			query.Set(name, value)
		}
	}
	var out RouteReleaseReview
	path := "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deploymentID) + "/route-review?" + query.Encode()
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
