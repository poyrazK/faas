// adr: 20261230093736
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
)

// IssueBrowserSourceMapUpload is the map of one script a deployment serves.
type IssueBrowserSourceMapUpload struct {
	// Path is where pages load the script from, without the host.
	Path string `json:"path"`
	// BundleSHA256 is the digest of the script itself.
	BundleSHA256 string `json:"bundle_sha256"`
	// Map is the Source Map v3 file. Its source text is not kept.
	Map json.RawMessage `json:"map"`
}

type PublishIssueBrowserSourceMapsRequest struct {
	Maps []IssueBrowserSourceMapUpload `json:"maps"`
}

type IssueBrowserSourceMapInfo struct {
	Path         string `json:"path"`
	BundleSHA256 string `json:"bundle_sha256"`
	// SizeBytes is the stored, compressed size.
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

type ListIssueBrowserSourceMapsResponse struct {
	Items []IssueBrowserSourceMapInfo `json:"items"`
}

func issueBrowserSourceMapPath(slug, deployment string) string {
	return issueAppPath(slug) + "/deployments/" + url.PathEscape(deployment) + "/issue-browser-source-maps"
}

// PublishIssueBrowserSourceMaps adds maps to a deployment and returns all it has.
func (c *Client) PublishIssueBrowserSourceMaps(ctx context.Context, slug, deployment string, in PublishIssueBrowserSourceMapsRequest) ([]IssueBrowserSourceMapInfo, error) {
	var out ListIssueBrowserSourceMapsResponse
	err := c.do(ctx, http.MethodPut, issueBrowserSourceMapPath(slug, deployment), in, &out)
	return out.Items, err
}

func (c *Client) ListIssueBrowserSourceMaps(ctx context.Context, slug, deployment string) ([]IssueBrowserSourceMapInfo, error) {
	var out ListIssueBrowserSourceMapsResponse
	err := c.do(ctx, http.MethodGet, issueBrowserSourceMapPath(slug, deployment), nil, &out)
	return out.Items, err
}

func (c *Client) DeleteIssueBrowserSourceMaps(ctx context.Context, slug, deployment string) error {
	return c.do(ctx, http.MethodDelete, issueBrowserSourceMapPath(slug, deployment), nil, nil)
}
