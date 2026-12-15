package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

type PreviewRequest struct {
	ParentApp    string `json:"parent_app,omitempty"`
	CommitSHA    string `json:"commit_sha"`
	DeploymentID string `json:"deployment_id"`
	Path         string `json:"path"`
}

func ValidPreviewReviewPath(path string) bool {
	return ValidDeploymentResponseCheckPath(path) && !strings.Contains(path, "?")
}

func (r PreviewRequest) Validate() error {
	if !ValidSourceConfigurationCommit(r.CommitSHA) || !ValidDeploymentResponseCheckID(r.DeploymentID) {
		return errors.New("the full PR head SHA and exact deployment UUID are required")
	}
	if !ValidPreviewReviewPath(r.Path) {
		return errors.New("use the verified app-relative GET path without query parameters")
	}
	if r.ParentApp != "" && !ValidAppSlug(r.ParentApp) {
		return errors.New("parent_app must be a valid app slug")
	}
	return nil
}

type PreviewRequestResult struct {
	RootSlug      string `json:"root_slug"`
	CommitSHA     string `json:"commit_sha"`
	DeploymentID  string `json:"deployment_id"`
	Path          string `json:"path"`
	HTTPStatus    int    `json:"http_status"`
	Body          string `json:"body"`
	BodyTruncated bool   `json:"body_truncated"`
}

func (c *Client) RequestPreview(ctx context.Context, slug string, request PreviewRequest) (PreviewRequestResult, error) {
	var out PreviewRequestResult
	if err := request.Validate(); err != nil {
		return out, err
	}
	if !ValidPreviewAppSlug(slug) {
		return out, errors.New("a valid PR preview root slug is required")
	}
	if err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, "/v1/preview/"+url.PathEscape(slug)+"/request", request, &out); err != nil {
		return PreviewRequestResult{}, err
	}
	if out.RootSlug != slug || out.CommitSHA != request.CommitSHA || out.Path != request.Path ||
		!ValidDeploymentResponseCheckID(out.DeploymentID) || !(PreviewVerificationRequest{DeploymentID: request.DeploymentID}).MatchesDeployment(out.DeploymentID) ||
		out.HTTPStatus < 200 || out.HTTPStatus > 599 || len(out.Body) > DeploymentResponseCheckMaxBodyBytes {
		return PreviewRequestResult{}, errors.New("preview request returned invalid release identity or response evidence")
	}
	return out, nil
}
