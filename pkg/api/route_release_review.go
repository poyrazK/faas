package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// RouteReleaseEvidenceSettleLag allows the public request envelope to drain
// and its completion telemetry to arrive before a release verdict can gate.
const RouteReleaseEvidenceSettleLag = CustomerRequestEnvelopeTimeout + RequestAnalyticsSettleLag

type RouteReleaseReviewOptions struct {
	Environment, Scope, Since, Until, BaselineDeployment string
}

const (
	RouteReleaseWindowReady               = "ready"
	RouteReleaseWindowOpen                = "open_window"
	RouteReleaseWindowUnavailable         = "window_unavailable"
	RouteReleaseWindowMissingBaseline     = "missing_baseline"
	RouteReleaseWindowAmbiguousBaseline   = "ambiguous_baseline"
	RouteReleaseWindowInsufficientOverlap = "insufficient_shared_minutes"
	RouteReleaseWindowBudgetsUnconfigured = "budgets_unconfigured"
)

// RouteReleaseReviewWindow identifies a closed comparison derived from retained canary traffic.
// The baseline and time bounds are present when Status is ready.
type RouteReleaseReviewWindow struct {
	AppID               string     `json:"app_id"`
	Scope               string     `json:"scope"`
	EnvironmentID       string     `json:"environment_id,omitempty"`
	CandidateDeployment string     `json:"candidate_deployment_id"`
	Status              string     `json:"status"`
	BaselineDeployment  string     `json:"baseline_deployment_id,omitempty"`
	From                *time.Time `json:"from,omitempty"`
	Until               *time.Time `json:"until,omitempty"`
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
	EvidenceSHA256      string                  `json:"evidence_sha256,omitempty"`
	Releases            []RouteTrafficRelease   `json:"releases"`
	Routes              []RouteReleaseReviewRow `json:"routes"`
}

// RouteReleaseReviewEvidence pins the evaluated review without mutable release markers.
type RouteReleaseReviewEvidence struct {
	Version             int                     `json:"version"`
	AppID               string                  `json:"app_id"`
	Scope               string                  `json:"scope"`
	EnvironmentID       string                  `json:"environment_id,omitempty"`
	BaselineDeployment  string                  `json:"baseline_deployment_id"`
	CandidateDeployment string                  `json:"candidate_deployment_id"`
	From                time.Time               `json:"from"`
	Until               time.Time               `json:"until"`
	Routes              []RouteReleaseReviewRow `json:"routes"`
}

func (r RouteReleaseReview) Evidence() RouteReleaseReviewEvidence {
	return RouteReleaseReviewEvidence{
		Version: 1, AppID: r.AppID, Scope: r.Scope, EnvironmentID: r.EnvironmentID,
		BaselineDeployment: r.BaselineDeployment, CandidateDeployment: r.CandidateDeployment,
		From: r.From, Until: r.Until, Routes: r.Routes,
	}
}

type RouteReleaseReviewSnapshot struct {
	EvidenceSHA256 string                     `json:"evidence_sha256"`
	SavedAt        time.Time                  `json:"saved_at"`
	Evidence       RouteReleaseReviewEvidence `json:"evidence"`
}

type RouteReleaseReviewSnapshotPage struct {
	Items      []RouteReleaseReviewSnapshot `json:"items"`
	NextBefore string                       `json:"next_before,omitempty"`
}

type SaveRouteReleaseReviewRequest struct {
	EvidenceSHA256 string `json:"evidence_sha256"`
	RequireCurrent bool   `json:"require_current,omitempty"`
}

func routeReleaseReviewPath(slug, deploymentID string, opts RouteReleaseReviewOptions) string {
	query := url.Values{}
	for name, value := range map[string]string{"environment": opts.Environment, "scope": opts.Scope, "since": opts.Since, "until": opts.Until, "baseline": opts.BaselineDeployment} {
		if value != "" {
			query.Set(name, value)
		}
	}
	return "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deploymentID) + "/route-review?" + query.Encode()
}

func (c *Client) GetAppRouteReleaseReview(ctx context.Context, slug, deploymentID string, opts RouteReleaseReviewOptions) (RouteReleaseReview, error) {
	var out RouteReleaseReview
	err := c.do(ctx, http.MethodGet, routeReleaseReviewPath(slug, deploymentID, opts), nil, &out)
	return out, err
}

func (c *Client) SaveAppRouteReleaseReview(ctx context.Context, slug, deploymentID string, opts RouteReleaseReviewOptions, request SaveRouteReleaseReviewRequest) (RouteReleaseReviewSnapshot, error) {
	var out RouteReleaseReviewSnapshot
	err := c.do(ctx, http.MethodPost, routeReleaseReviewPath(slug, deploymentID, opts), request, &out)
	return out, err
}

func (c *Client) ListAppRouteReleaseReviews(ctx context.Context, slug, deploymentID, environment, scope, before string) (RouteReleaseReviewSnapshotPage, error) {
	query := url.Values{"environment": {environment}, "scope": {scope}, "before": {before}}
	return c.listAppRouteReleaseReviews(ctx, slug, deploymentID, query)
}

// GetSavedAppRouteReleaseReview reads the review with the given digest, or
// returns nil when that digest has no match in the selected release and scope.
func (c *Client) GetSavedAppRouteReleaseReview(ctx context.Context, slug, deploymentID, environment, scope, digest string) (*RouteReleaseReviewSnapshot, error) {
	query := url.Values{"environment": {environment}, "scope": {scope}}
	return c.getSavedAppRouteReleaseReview(ctx, slug, deploymentID, digest, query)
}

// GetSavedAppRouteReleaseReviewByEnvironmentID reads a saved review in the
// original environment, including after that environment has been deleted.
func (c *Client) GetSavedAppRouteReleaseReviewByEnvironmentID(ctx context.Context, slug, deploymentID, environmentID, digest string) (*RouteReleaseReviewSnapshot, error) {
	if environmentID == "" {
		return nil, errors.New("saved route review environment ID is required")
	}
	return c.getSavedAppRouteReleaseReview(ctx, slug, deploymentID, digest, url.Values{"environment_id": {environmentID}})
}

func (c *Client) getSavedAppRouteReleaseReview(ctx context.Context, slug, deploymentID, digest string, query url.Values) (*RouteReleaseReviewSnapshot, error) {
	if digest == "" {
		return nil, errors.New("saved route review digest is required")
	}
	query.Set("evidence_sha256", digest)
	page, err := c.listAppRouteReleaseReviews(ctx, slug, deploymentID, query)
	if err != nil {
		return nil, err
	}
	if page.NextBefore != "" || len(page.Items) > 1 || (len(page.Items) == 1 && page.Items[0].EvidenceSHA256 != digest) {
		return nil, errors.New("response did not contain the requested saved route review digest")
	}
	if len(page.Items) == 0 {
		return nil, nil
	}
	return &page.Items[0], nil
}

func (c *Client) listAppRouteReleaseReviews(ctx context.Context, slug, deploymentID string, query url.Values) (RouteReleaseReviewSnapshotPage, error) {
	var out RouteReleaseReviewSnapshotPage
	for name := range query {
		if query.Get(name) == "" {
			query.Del(name)
		}
	}
	path := "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deploymentID) + "/route-reviews?" + query.Encode()
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) GetAppRouteReleaseReviewWindow(ctx context.Context, slug, deploymentID, environment, scope string) (RouteReleaseReviewWindow, error) {
	var out RouteReleaseReviewWindow
	query := url.Values{}
	if environment != "" {
		query.Set("environment", environment)
	}
	if scope != "" {
		query.Set("scope", scope)
	}
	path := "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deploymentID) + "/route-review-window?" + query.Encode()
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
