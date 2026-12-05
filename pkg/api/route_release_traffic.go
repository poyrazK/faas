package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type RouteReleaseOptions struct {
	RouteTrafficOptions
	BaselineDeployment, CandidateDeployment string
}

type RouteTrafficRelease struct {
	DeploymentID   string    `json:"deployment_id"`
	Revision       int32     `json:"revision,omitempty"`
	CommitSHA      string    `json:"commit_sha,omitempty"`
	Status         string    `json:"status"`
	TrafficPercent *int32    `json:"traffic_percent,omitempty"`
	MarkerAt       time.Time `json:"marker_at"`
	MarkerKind     string    `json:"marker_kind"`
}

type RouteReleaseComparison struct {
	BaselineDeployment  string               `json:"baseline_deployment_id"`
	CandidateDeployment string               `json:"candidate_deployment_id"`
	Baseline            RouteTrafficWindow   `json:"baseline"`
	Candidate           RouteTrafficWindow   `json:"candidate"`
	Verdict             *RouteReleaseVerdict `json:"verdict,omitempty"`
	EvidenceSHA256      string               `json:"evidence_sha256,omitempty"`
}

// RouteReleaseVerdict applies the current route budget to shared settled
// observation minutes. It has no rollout or recovery side effects.
type RouteReleaseVerdict struct {
	Status               string                      `json:"status"`
	Reason               string                      `json:"reason"`
	BudgetSource         string                      `json:"budget_source,omitempty"`
	BudgetRevision       *int64                      `json:"budget_revision,omitempty"`
	SharedMinutes        int64                       `json:"shared_minutes"`
	MinimumSharedMinutes int64                       `json:"minimum_shared_minutes,omitempty"`
	TelemetryGaps        []string                    `json:"telemetry_gaps,omitempty"`
	From                 *time.Time                  `json:"from,omitempty"`
	Until                *time.Time                  `json:"until,omitempty"`
	BaselineRequests     *int64                      `json:"baseline_requests,omitempty"`
	CandidateRequests    *int64                      `json:"candidate_requests,omitempty"`
	Signals              []RouteReleaseVerdictSignal `json:"signals"`
}

type RouteReleaseVerdictSignal struct {
	Metric          string   `json:"metric"`
	Status          string   `json:"status"`
	Reason          string   `json:"reason"`
	Threshold       float64  `json:"threshold"`
	MinimumRequests int64    `json:"minimum_requests"`
	Baseline        *float64 `json:"baseline,omitempty"`
	Candidate       *float64 `json:"candidate,omitempty"`
	Delta           *float64 `json:"delta,omitempty"`
}

type RouteReleaseTraffic struct {
	AppID                  string                  `json:"app_id"`
	Scope                  string                  `json:"scope"`
	EnvironmentID          string                  `json:"environment_id,omitempty"`
	Method                 string                  `json:"method"`
	Path                   string                  `json:"path"`
	From                   time.Time               `json:"from"`
	Until                  time.Time               `json:"until"`
	MinimumRequests        int64                   `json:"minimum_requests"`
	MinimumLatencyRequests int64                   `json:"minimum_latency_requests"`
	Releases               []RouteTrafficRelease   `json:"releases"`
	ReleasesTruncated      bool                    `json:"releases_truncated,omitempty"`
	Comparison             *RouteReleaseComparison `json:"comparison,omitempty"`
}

func (c *Client) GetAppRouteReleases(ctx context.Context, slug string, opts RouteReleaseOptions) (RouteReleaseTraffic, error) {
	query := routeReleaseQueryValues(opts)
	var out RouteReleaseTraffic
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/routes/releases?"+query.Encode(), nil, &out)
	return out, err
}

func routeReleaseQueryValues(opts RouteReleaseOptions) url.Values {
	query := routeTrafficQueryValues(opts.RouteTrafficOptions)
	if opts.BaselineDeployment != "" {
		query.Set("baseline", opts.BaselineDeployment)
	}
	if opts.CandidateDeployment != "" {
		query.Set("candidate", opts.CandidateDeployment)
	}
	return query
}
