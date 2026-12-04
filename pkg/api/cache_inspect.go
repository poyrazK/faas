package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	CacheInspectControlSuffix      = "/cache-inspect"
	CacheInspectBatchControlSuffix = "/cache-inspect-batch"

	// CacheInspectProbeTimeout bounds gateway inspection work within a probe.
	CacheInspectProbeTimeout = 2 * time.Second
)

// InspectEdgeRuleCache reads cache metadata for a public URL without waking the app.
func (c *Client) InspectEdgeRuleCache(ctx context.Context, slug, ruleID string, req CacheInspectRequest) (CacheInspectResult, error) {
	var out CacheInspectResult
	path := "/v1/apps/" + url.PathEscape(slug) + "/edge-rules/" + url.PathEscape(ruleID) + CacheInspectControlSuffix
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, path, req, &out)
	return out, err
}

type CacheInspectRequest struct {
	Host string `json:"host,omitempty"`
	Path string `json:"path"`
}

type CacheInspectResult struct {
	ContentVersion  string `json:"content_version,omitempty"`
	State           string `json:"state"`
	Tier            string `json:"tier,omitempty"`
	Reason          string `json:"reason,omitempty"`
	AgeSeconds      *int64 `json:"age_seconds,omitempty"`
	FreshForSeconds *int64 `json:"fresh_for_seconds,omitempty"`
}

type CacheInspectControlRequest struct {
	CacheInspectRequest
	AppID  string `json:"app_id"`
	RuleID string `json:"rule_id"`
}

type CacheInspectControlResponse struct {
	AppID  string             `json:"app_id"`
	RuleID string             `json:"rule_id"`
	Result CacheInspectResult `json:"result"`
	// FreshUntil is the gateway-observed deadline. Older gateways omit it.
	FreshUntil time.Time `json:"fresh_until,omitzero"`
}

// ParseCacheCheckPath preserves escapes, query ordering, and an empty query.
func ParseCacheCheckPath(path, method string) (*url.URL, error) {
	if len(path) > 4096 || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "#\\") {
		return nil, errors.New("invalid cache check path")
	}
	target, err := url.ParseRequestURI(path)
	if err != nil || target.IsAbs() || target.Host != "" || EdgeRuleMethodOverride(method, nil, target.RawQuery) != "" {
		return nil, errors.New("invalid cache check path")
	}
	return target, nil
}
