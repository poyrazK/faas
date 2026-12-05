package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// RouteReleaseVerdictEvidence contains only the evaluated pair and its scope.
// Release markers and currently configured traffic weights can change.
type RouteReleaseVerdictEvidence struct {
	Version       int                    `json:"version"`
	AppID         string                 `json:"app_id"`
	Scope         string                 `json:"scope"`
	EnvironmentID string                 `json:"environment_id,omitempty"`
	Method        string                 `json:"method"`
	Path          string                 `json:"path"`
	From          time.Time              `json:"from"`
	Until         time.Time              `json:"until"`
	Comparison    RouteReleaseComparison `json:"comparison"`
}

type RouteReleaseVerdictSnapshot struct {
	EvidenceSHA256 string                      `json:"evidence_sha256"`
	SavedAt        time.Time                   `json:"saved_at"`
	Evidence       RouteReleaseVerdictEvidence `json:"evidence"`
}

type RouteReleaseVerdictSnapshotPage struct {
	Items      []RouteReleaseVerdictSnapshot `json:"items"`
	NextBefore string                        `json:"next_before,omitempty"`
}

type SaveRouteReleaseVerdictRequest struct {
	EvidenceSHA256 string `json:"evidence_sha256"`
	RequireCurrent bool   `json:"require_current,omitempty"`
}

func (c *Client) SaveAppRouteReleaseVerdict(ctx context.Context, slug string, opts RouteReleaseOptions, request SaveRouteReleaseVerdictRequest) (RouteReleaseVerdictSnapshot, error) {
	var out RouteReleaseVerdictSnapshot
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/routes/verdicts?"+routeReleaseQueryValues(opts).Encode(), request, &out)
	return out, err
}

func (c *Client) ListAppRouteReleaseVerdicts(ctx context.Context, slug, deploymentID, before string) (RouteReleaseVerdictSnapshotPage, error) {
	var out RouteReleaseVerdictSnapshotPage
	path := "/v1/apps/" + url.PathEscape(slug) + "/deployments/" + url.PathEscape(deploymentID) + "/route-verdicts"
	if before != "" {
		path += "?" + (url.Values{"before": {before}}).Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}
