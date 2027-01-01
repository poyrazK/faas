package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
)

// BuildCacheTurboPath is the API path Turborepo's TURBO_API names
// (ADR-20270101141700).
const BuildCacheTurboPath = "/v1/build-cache/turbo"

// BuildCachePath returns the API path of the cache for a build tool other than
// Turborepo.
func BuildCachePath(tool string) string { return "/v1/build-cache/" + tool }

// buildCacheTagHeader carries a note the cache keeps with a file.
const buildCacheTagHeader = "X-Artifact-Tag"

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
	// SavedMS is how long the tasks of all hits ran when they were cached. Only
	// Turborepo tells.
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

// GetBuildCacheFile opens one file of the build cache and returns the tag it
// was stored with. The context bounds the whole download.
func (c *Client) GetBuildCacheFile(ctx context.Context, tool, key string) (io.ReadCloser, string, error) {
	resp, err := c.buildCacheFile(ctx, http.MethodGet, tool, key, "", nil, 0)
	if err != nil {
		return nil, "", err
	}
	return resp.Body, resp.Header.Get(buildCacheTagHeader), nil
}

// PutBuildCacheFile stores one file of size bytes in the build cache.
func (c *Client) PutBuildCacheFile(ctx context.Context, tool, key, tag string, body io.Reader, size int64) error {
	resp, err := c.buildCacheFile(ctx, http.MethodPut, tool, key, tag, body, size)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (c *Client) buildCacheFile(ctx context.Context, method, tool, key, tag string, body io.Reader, size int64) (*http.Response, error) {
	if size == 0 {
		body = nil // net/http reads a non-nil body of length 0 as one of unknown length
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+BuildCachePath(tool)+"/"+key, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+c.token)
	if tag != "" {
		req.Header.Set(buildCacheTagHeader, tag)
	}
	clone := *c.http
	clone.Timeout = 0 // the context bounds it
	clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := clone.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the API: %w", err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := readBoundedResponse(resp, maxResponseBodyBytes)
	if err != nil {
		return nil, err
	}
	return nil, apiErrorFromResponse(resp, data)
}
