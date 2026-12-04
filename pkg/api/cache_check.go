package api

import (
	"context"
	"net/http"
	"net/url"
)

type CacheCheckRequest struct {
	Host   string `json:"host,omitempty"`
	Path   string `json:"path"`
	Method string `json:"method,omitempty"`
}

type CacheCheckResult struct {
	Status     int    `json:"status"`
	Outcome    string `json:"outcome"`
	Reason     string `json:"reason,omitempty"`
	AgeSeconds *int64 `json:"age_seconds,omitempty"`
}

// CheckEdgeRuleCache sends one anonymous request through the gateway for an enabled rule.
// A cache miss can wake the app. Supply a stable idempotency key when retrying.
func (c *Client) CheckEdgeRuleCache(ctx context.Context, slug, ruleID string, request CacheCheckRequest, idempotencyKey string) (CacheCheckResult, error) {
	path := "/v1/apps/" + url.PathEscape(slug) + "/edge-rules/" + url.PathEscape(ruleID) + "/cache-check"
	var out CacheCheckResult
	return out, c.doWithIdempotencyKey(ctx, http.MethodPost, path, request, &out, idempotencyKey)
}
