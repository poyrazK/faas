package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// PreviewStatusResponse is the SDK read model used by preview-aware tooling.
// The latest deployment is optional because a preview can be provisioned
// before its first source-ref deployment is accepted by the queue.
type PreviewStatusResponse struct {
	App              AppResponse         `json:"app"`
	LatestDeployment *DeploymentResponse `json:"latest_deployment,omitempty"`
}

// GetPreviewRepairEnvironment resolves the environment for an exact workload
// without asking a workload-scoped connection to read its siblings.
func (c *Client) GetPreviewRepairEnvironment(ctx context.Context, app AppResponse) (*PreviewEnvironmentStatusResponse, error) {
	environment, err := c.GetRecordedPreviewEnvironment(ctx, app)
	if environment != nil || err != nil || app.PreviewPRNumber <= 0 {
		return environment, err
	}
	var selected PreviewEnvironmentStatusResponse
	path := "/v1/preview/" + url.PathEscape(app.Slug) + "/environment?workload=true"
	if err := c.do(ctx, http.MethodGet, path, nil, &selected); err != nil {
		var problem *APIError
		if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
			return nil, nil
		}
		return nil, err
	}
	if len(selected.Members) != 1 || selected.Member(app.ID, app.Slug) == nil ||
		selected.TotalWorkloads < 2 || selected.PRNumber != app.PreviewPRNumber ||
		selected.RootSlug != "" || !ValidSourceConfigurationCommit(selected.CommitSHA) {
		return nil, fmt.Errorf("preview workload status does not match %s", app.Slug)
	}
	return &selected, nil
}

func (e *PreviewEnvironmentStatusResponse) Member(appID, slug string) *PreviewEnvironmentMemberResponse {
	for i := range e.Members {
		if e.Members[i].AppID == appID && e.Members[i].Slug == slug {
			return &e.Members[i]
		}
	}
	return nil
}

// PRPreviewParentSlug extracts and validates the parent encoded in a PR slug.
func PRPreviewParentSlug(slug string, prNumber int) string {
	parent, ok := strings.CutPrefix(slug, fmt.Sprintf("pr-%d-", prNumber))
	canonical, err := PRPreviewSlug(parent, prNumber)
	if !ok || err != nil || canonical != slug {
		return ""
	}
	return parent
}

// GetPreviewSlug returns the dedicated preview resource in one request. The
// path-shaped name is the generated-SDK coverage contract.
func (c *Client) GetPreviewSlug(ctx context.Context, slug string) (PreviewResourceResponse, error) {
	var out PreviewResourceResponse
	path := "/v1/preview/" + url.PathEscape(slug)
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// GetPreview is the ergonomic alias used by preview-aware tooling.
func (c *Client) GetPreview(ctx context.Context, slug string) (PreviewResourceResponse, error) {
	return c.GetPreviewSlug(ctx, slug)
}

// PRPreviewSlug resolves the stable preview app name for a parent and PR.
func PRPreviewSlug(parent string, prNumber int) (string, error) {
	slug := fmt.Sprintf("pr-%d-%s", prNumber, parent)
	if !ValidAppSlug(parent) || IsPreviewAppSlug(parent) || prNumber <= 0 || !ValidPreviewAppSlug(slug) {
		return "", fmt.Errorf("provide a valid parent app slug and positive pull request number")
	}
	return slug, nil
}

// GetPreviewEnvironmentStatus reads the recorded set by its root preview slug.
func (c *Client) GetPreviewEnvironmentStatus(ctx context.Context, slug string) (PreviewEnvironmentStatusResponse, error) {
	return c.getPreviewEnvironmentStatus(ctx, slug, "")
}

func (c *Client) getPreviewEnvironmentStatus(ctx context.Context, slug, verificationPath string) (PreviewEnvironmentStatusResponse, error) {
	var out PreviewEnvironmentStatusResponse
	path := "/v1/preview/" + url.PathEscape(slug) + "/environment"
	if verificationPath != "" {
		path += "?verification_path=" + url.QueryEscape(verificationPath)
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return PreviewEnvironmentStatusResponse{}, err
	}
	return out, nil
}

// GetRecordedPreviewEnvironment finds the whole-set status attached to an app.
// Developer and legacy previews can still be read through their app resource.
func (c *Client) GetRecordedPreviewEnvironment(ctx context.Context, app AppResponse) (*PreviewEnvironmentStatusResponse, error) {
	return c.getRecordedPreviewEnvironment(ctx, app, "")
}

// GetRecordedPreviewEnvironmentForPath asks for the retained verification of
// a specific GET without changing the preview's configured response check.
func (c *Client) GetRecordedPreviewEnvironmentForPath(ctx context.Context, app AppResponse, path string) (*PreviewEnvironmentStatusResponse, error) {
	if !ValidPreviewReviewPath(path) {
		return nil, ErrValidation("a preview verification path without a query is required")
	}
	return c.getRecordedPreviewEnvironment(ctx, app, path)
}

func (c *Client) getRecordedPreviewEnvironment(ctx context.Context, app AppResponse, path string) (*PreviewEnvironmentStatusResponse, error) {
	if app.PreviewPRNumber <= 0 {
		return nil, nil
	}
	environment, err := c.getPreviewEnvironmentStatus(ctx, app.Slug, path)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusNotFound {
			return nil, nil
		}
		return nil, err
	}
	if environment.RootSlug != app.Slug || environment.PRNumber != app.PreviewPRNumber || environment.CommitSHA == "" ||
		environment.RootMember(app.ID) == nil ||
		environment.Diagnosis != nil && (environment.Diagnosis.CommitSHA != environment.CommitSHA || environment.Diagnosis.Phase != environment.Phase) {
		return nil, fmt.Errorf("preview environment status does not match %s", app.Slug)
	}
	return &environment, nil
}

// RootMember returns the recorded root for the requested app identity.
func (e *PreviewEnvironmentStatusResponse) RootMember(appID string) *PreviewEnvironmentMemberResponse {
	for i := range e.Members {
		member := &e.Members[i]
		if member.AppID == appID && member.Slug == e.RootSlug {
			return member
		}
	}
	return nil
}

// GetPreviewStatus returns preview metadata and its newest deployment in one
// typed helper. A missing latest deployment is a valid empty state, while a
// non-preview app remains an error so callers cannot accidentally wait on
// production traffic.
//
// It reads GET /v1/preview/{slug} first: that route accepts the credentials a
// pull request's CI holds, an app-bound deploy token or a preview-read bearer,
// which /v1/apps refuses (ADR-20261105090226). A 404 falls back to the app
// routes, which name a production app or an unknown slug precisely.
func (c *Client) GetPreviewStatus(ctx context.Context, slug string) (PreviewStatusResponse, error) {
	var out PreviewStatusResponse
	resource, err := c.GetPreviewSlug(ctx, slug)
	if err == nil && resource.App.PreviewOfSlug != "" {
		return PreviewStatusResponse{App: resource.App, LatestDeployment: resource.LatestDeployment}, nil
	}
	var routeErr *APIError
	if err != nil && (!errors.As(err, &routeErr) || routeErr.Problem.Status != http.StatusNotFound) {
		return out, err
	}
	app, err := c.GetApp(ctx, slug)
	if err != nil {
		return out, err
	}
	if app.PreviewOfSlug == "" {
		return out, fmt.Errorf("%q is a production app, not a preview", slug)
	}
	out.App = app
	deployment, err := c.GetLatestAppDeployment(ctx, slug)
	if err == nil {
		out.LatestDeployment = &deployment
		return out, nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Status == 404 {
		return out, nil
	}
	return PreviewStatusResponse{}, err
}

// GetPreviewBrowserCheck reopens a browser run for this preview by its durable ID.
func (c *Client) GetPreviewBrowserCheck(ctx context.Context, slug, id string) (PreviewBrowserCheck, error) {
	var out PreviewBrowserCheck
	err := c.do(ctx, http.MethodGet, "/v1/preview/"+url.PathEscape(slug)+"/browser-checks/"+url.PathEscape(id), nil, &out)
	return out, err
}
