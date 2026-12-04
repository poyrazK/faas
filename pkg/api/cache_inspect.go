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

	// CacheInspectRequestMaxBytes allows a 4 KiB path and a hostname even
	// when the caller uses JSON unicode escapes.
	CacheInspectRequestMaxBytes = 32 << 10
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
	AppID           string                       `json:"app_id"`
	RuleID          string                       `json:"rule_id"`
	Result          CacheInspectResult           `json:"result"`
	FreshnessTiming *CacheInspectFreshnessTiming `json:"freshness_timing,omitempty"`
	// These deadlines are local to the gateway. The control handler converts
	// them to remaining durations before forwarding the observation.
	FreshUntil  time.Time `json:"-"`
	UsableUntil time.Time `json:"-"`
}

// CacheInspectFreshnessTiming measures durations on the gateway at response
// time. The API server uses its own request times to bound expiry.
type CacheInspectFreshnessTiming struct {
	Remaining       time.Duration  `json:"remaining_ns"`
	UsableRemaining *time.Duration `json:"usable_remaining_ns,omitempty"`
	ServerElapsed   time.Duration  `json:"server_elapsed_ns"`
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
