package api

import (
	"context"
	"fmt"
	"net/http"
)

// BuildCacheTurboPath is the API path Turborepo's TURBO_API names
// (ADR-20270101141700).
const BuildCacheTurboPath = "/v1/build-cache/turbo"

// BuildCache is what an account's shared build cache holds and what it did in
// the last WindowDays days.
type BuildCache struct {
	Bytes         int64 `json:"bytes"`
	LimitBytes    int64 `json:"limit_bytes"`
	Entries       int64 `json:"entries"`
	IdleDays      int   `json:"idle_days"`
	EntryMaxBytes int64 `json:"entry_max_bytes"`
	WindowDays    int   `json:"window_days"`
	Hits          int64 `json:"hits"`
	Misses        int64 `json:"misses"`
	Uploads       int64 `json:"uploads"`
	// DownloadedBytes and UploadedBytes are file bytes of hits and uploads.
	DownloadedBytes int64 `json:"downloaded_bytes"`
	UploadedBytes   int64 `json:"uploaded_bytes"`
	// SavedMS is how long the tasks of all hits ran when they were cached.
	SavedMS int64 `json:"saved_ms"`
}

// BuildCacheCleared answers a clear.
type BuildCacheCleared struct {
	Entries int64 `json:"entries"`
}

// ErrPlanBuildCacheNotAllowed refuses the build cache on a plan without one.
func ErrPlanBuildCacheNotAllowed(p Plan) *Problem {
	return NewProblem(http.StatusPaymentRequired, CodePlanFeatureGated, "Build cache unavailable on this plan",
		fmt.Sprintf("the %s plan does not include the shared build cache; upgrade to Hobby or above.", p)).
		WithLimit(0, 1).WithDocs(docsBase + "/plans")
}

// GetBuildCache returns the account's build cache use.
func (c *Client) GetBuildCache(ctx context.Context) (BuildCache, error) {
	var out BuildCache
	return out, c.do(ctx, "GET", "/v1/build-cache", nil, &out)
}

// ClearBuildCache removes every entry of the account's build cache.
func (c *Client) ClearBuildCache(ctx context.Context) (BuildCacheCleared, error) {
	var out BuildCacheCleared
	return out, c.do(ctx, "DELETE", "/v1/build-cache", nil, &out)
}
