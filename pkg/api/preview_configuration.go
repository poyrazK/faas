package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

const (
	PreviewConfigurationProvisioning = "provisioning"
	PreviewConfigurationRetryEvent   = "preview_configuration_retry"
)

// PreviewConfigurationReport describes the configuration available to one
// recorded PR preview. The scope names where its parent supplies test values.
type PreviewConfigurationReport struct {
	CommitSHA string                     `json:"commit_sha"`
	Scope     string                     `json:"scope"`
	Status    string                     `json:"status"`
	Checks    []SourceConfigurationCheck `json:"checks"`
}

type PreviewConfigurationRetryRequest struct {
	CommitSHA string `json:"commit_sha"`
	ParentApp string `json:"parent_app,omitempty"`
}

func (r PreviewConfigurationRetryRequest) Validate() error {
	if !ValidSourceConfigurationCommit(r.CommitSHA) || r.ParentApp != "" && !ValidAppSlug(r.ParentApp) {
		return fmt.Errorf("a full lowercase pull request head SHA and, if supplied, a valid parent app are required")
	}
	return nil
}

type PreviewConfigurationRetryResponse struct {
	RootSlug  string `json:"root_slug"`
	CommitSHA string `json:"commit_sha"`
	Status    string `json:"status"`
}

func (c *Client) RetryPreviewConfiguration(ctx context.Context, slug string, req PreviewConfigurationRetryRequest) (PreviewConfigurationRetryResponse, error) {
	var out PreviewConfigurationRetryResponse
	if err := req.Validate(); err != nil {
		return out, err
	}
	if !ValidPreviewAppSlug(slug) {
		return out, fmt.Errorf("a valid PR preview root slug is required")
	}
	if err := c.do(ctx, http.MethodPost, "/v1/preview/"+url.PathEscape(slug)+"/configuration/retry", req, &out); err != nil {
		return PreviewConfigurationRetryResponse{}, err
	}
	if out.RootSlug != slug || out.CommitSHA != req.CommitSHA || out.Status != "retry_requested" {
		return PreviewConfigurationRetryResponse{}, fmt.Errorf("preview retry did not identify the requested preview and commit")
	}
	return out, nil
}
