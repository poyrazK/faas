package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type CacheSavedCheckRequest struct {
	RuleID     string              `json:"rule_id"`
	Inspection CacheInspectRequest `json:"inspection"`
}

type CacheSavedCheckVersionRequest struct {
	ExpectedContentVersion *string `json:"expected_content_version"`
}

type CacheSavedCheck struct {
	CacheSavedCheckRequest
	ExpectedContentVersion string              `json:"expected_content_version,omitempty"`
	ID                     string              `json:"id"`
	LastRun                *CacheSavedCheckRun `json:"last_run,omitempty"`
}

type CacheSavedCheckRun struct {
	ExpectedContentVersion string                         `json:"expected_content_version,omitempty"`
	CheckedAt              time.Time                      `json:"checked_at"`
	Result                 *CacheInspectResult            `json:"result,omitempty"`
	NeedsUpdate            bool                           `json:"needs_update,omitempty"`
	Gateways               []CacheSavedCheckGatewayResult `json:"gateways,omitempty"`
	Detail                 string                         `json:"detail,omitempty"`
}

// CacheSavedCheckGatewayResult is the metadata observed on one serving gateway.
// CheckedAt is the batch completion time used to calculate remaining freshness.
type CacheSavedCheckGatewayResult struct {
	GatewayID string             `json:"gateway_id,omitempty"`
	CheckedAt time.Time          `json:"checked_at"`
	Responded bool               `json:"responded"`
	Result    CacheInspectResult `json:"result"`
}

func cacheSavedChecksPath(slug string) string {
	return "/v1/apps/" + url.PathEscape(slug) + "/cache-saved-checks"
}

// ListCacheSavedChecks reads the app's saved cache checks.
func (c *Client) ListCacheSavedChecks(ctx context.Context, slug string) ([]CacheSavedCheck, error) {
	var out []CacheSavedCheck
	err := c.do(ctx, http.MethodGet, cacheSavedChecksPath(slug), nil, &out)
	return out, err
}

// CreateCacheSavedCheck saves a public URL for metadata-only inspection.
func (c *Client) CreateCacheSavedCheck(ctx context.Context, slug string, req CacheSavedCheckRequest) (CacheSavedCheck, error) {
	var out CacheSavedCheck
	err := c.do(ctx, http.MethodPost, cacheSavedChecksPath(slug), req, &out)
	return out, err
}

// RunCacheSavedCheck inspects a saved URL and records its latest observation.
func (c *Client) RunCacheSavedCheck(ctx context.Context, slug, checkID string, allGateways bool) (CacheSavedCheck, error) {
	var out CacheSavedCheck
	path := cacheSavedChecksPath(slug) + "/" + url.PathEscape(checkID) + "/run"
	if allGateways {
		path += "?all_gateways=true"
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, nil, &out)
	return out, err
}

// SetCacheSavedCheckVersion sets or clears the expected version for a saved check.
func (c *Client) SetCacheSavedCheckVersion(ctx context.Context, slug, checkID, version string) (CacheSavedCheck, error) {
	var out CacheSavedCheck
	path := cacheSavedChecksPath(slug) + "/" + url.PathEscape(checkID)
	err := c.do(ctx, http.MethodPatch, path, CacheSavedCheckVersionRequest{ExpectedContentVersion: &version}, &out)
	return out, err
}

// DeleteCacheSavedCheck removes a saved cache check.
func (c *Client) DeleteCacheSavedCheck(ctx context.Context, slug, checkID string) error {
	return c.do(ctx, http.MethodDelete, cacheSavedChecksPath(slug)+"/"+url.PathEscape(checkID), nil, nil)
}
