package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	PreviewFixTrackWaiting  = "waiting_for_deployment"
	PreviewFixTrackSelected = "deployment_selected"
	PreviewFixTrackClosed   = "preview_closed"

	PreviewFixPublicationWaiting     = "waiting_for_verification"
	PreviewFixPublicationUnavailable = "verification_unavailable"
)

type PreviewFixTrackingOptions struct {
	PublishComparison bool `json:"publish_comparison,omitempty"`
}

type PreviewFixTrackingResponse struct {
	Preview            string `json:"preview"`
	FailedDeploymentID string `json:"failed_deployment_id"`
	FixCommitSHA       string `json:"fix_commit_sha"`
	FixDeploymentID    string `json:"fix_deployment_id,omitempty"`
	Status             string `json:"status"`
	PublicationStatus  string `json:"publication_status,omitempty"`
	GitHubCheckURL     string `json:"github_check_url,omitempty"`
}

func (c *Client) PutAppsSlugPreviewFixTracksPreviewIDCommit(ctx context.Context, parent, preview, id, commit string, options ...PreviewFixTrackingOptions) (PreviewFixTrackingResponse, error) {
	var body any
	if len(options) > 0 && options[0].PublishComparison {
		body = options[0]
	}
	return c.previewFixTrack(ctx, http.MethodPut, parent, preview, id, commit, body)
}

func (c *Client) GetAppsSlugPreviewFixTracksPreviewIDCommit(ctx context.Context, parent, preview, id, commit string) (PreviewFixTrackingResponse, error) {
	return c.previewFixTrack(ctx, http.MethodGet, parent, preview, id, commit, nil)
}

func (c *Client) previewFixTrack(ctx context.Context, method, parent, preview, id, commit string, body any) (PreviewFixTrackingResponse, error) {
	var out PreviewFixTrackingResponse
	if !ValidAppSlug(parent) || !ValidPreviewAppSlug(preview) || !ValidDeploymentResponseCheckID(id) || !ValidSourceConfigurationCommit(commit) {
		return out, fmt.Errorf("provide the parent app, preview, failed deployment UUID and full fix commit SHA")
	}
	path := "/v1/apps/" + url.PathEscape(parent) + "/preview-fix-tracks/" + url.PathEscape(preview) + "/" + url.PathEscape(id) + "/" + url.PathEscape(commit)
	if err := c.do(ctx, method, path, body, &out); err != nil {
		return PreviewFixTrackingResponse{}, err
	}
	if out.Preview != preview || out.FixCommitSHA != commit ||
		!strings.EqualFold(strings.ReplaceAll(out.FailedDeploymentID, "-", ""), strings.ReplaceAll(id, "-", "")) ||
		!ValidDeploymentResponseCheckID(out.FailedDeploymentID) {
		return PreviewFixTrackingResponse{}, fmt.Errorf("tracking receipt did not match the selected release and commit")
	}
	if out.Status == PreviewFixTrackSelected && ValidDeploymentResponseCheckID(out.FixDeploymentID) ||
		(out.Status == PreviewFixTrackWaiting || out.Status == PreviewFixTrackClosed) && out.FixDeploymentID == "" {
		return out, nil
	}
	return PreviewFixTrackingResponse{}, fmt.Errorf("tracking receipt did not identify a valid deployment selection")
}
