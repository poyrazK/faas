package api

import (
	"context"
	"net/url"
	"time"
)

// DebugRouteDiscoveryLimit bounds the ranked findings in one route check.
const DebugRouteDiscoveryLimit = 10

type DebugRouteFinding struct {
	Route        DebugRouteSelector `json:"route"`
	RequestCount int64              `json:"request_count"`
	ServerErrors int64              `json:"server_errors"`
	Reason       string             `json:"reason"`
}

type DebugRouteDiscovery struct {
	AppID                 string                    `json:"app_id"`
	Scope                 string                    `json:"scope"`
	ProjectID             string                    `json:"project_id,omitempty"`
	EnvironmentID         string                    `json:"environment_id,omitempty"`
	WindowStart           time.Time                 `json:"window_start"`
	WindowEnd             time.Time                 `json:"window_end"`
	ServingDeploymentIDs  []string                  `json:"serving_deployment_ids"`
	Coverage              string                    `json:"coverage"`
	Reason                string                    `json:"reason,omitempty"`
	AttributionIncomplete bool                      `json:"attribution_incomplete"`
	Findings              []DebugRouteFinding       `json:"findings"`
	Truncated             bool                      `json:"truncated"`
	Latency               *DebugRouteLatencyFinding `json:"latency,omitempty"`
	StartupGroup          string                    `json:"startup_group,omitempty"`
}

// ValidDebugRouteStartupGroup reports whether a startup group can be selected.
func ValidDebugRouteStartupGroup(group string) bool {
	return group == "warm" || group == "cold-start"
}

// DebugRouteLatencyWindow measures count-weighted retained route latency for one release.
type DebugRouteLatencyWindow struct {
	WindowStart  time.Time `json:"window_start"`
	WindowEnd    time.Time `json:"window_end"`
	DeploymentID string    `json:"deployment_id"`
	RequestCount int64     `json:"request_count"`
	P95MS        int       `json:"p95_ms"`
}

type DebugRouteLatencySample struct {
	DebugRouteRecoveryExample
	LatencyMS int `json:"latency_ms"`
}

type DebugRouteLatencyCohortWindow struct {
	RequestCount int64 `json:"request_count"`
	P95MS        *int  `json:"p95_ms,omitempty"`
}

type DebugRouteLatencyCohort struct {
	Baseline DebugRouteLatencyCohortWindow `json:"baseline"`
	Current  DebugRouteLatencyCohortWindow `json:"current"`
}

// DebugRouteLatencyStartupWindow splits one observed window by cold-start status.
type DebugRouteLatencyStartupWindow struct {
	Warm      DebugRouteLatencyCohortWindow `json:"warm"`
	ColdStart DebugRouteLatencyCohortWindow `json:"cold_start"`
}

// DebugRouteLatencyStartupBreakdown splits the measured windows by cold-start status.
type DebugRouteLatencyStartupBreakdown struct {
	Warm      DebugRouteLatencyCohort `json:"warm"`
	ColdStart DebugRouteLatencyCohort `json:"cold_start"`
}

type DebugRouteLatencyFinding struct {
	Route            DebugRouteSelector                 `json:"route"`
	BaselineBasis    string                             `json:"baseline_basis"`
	Baseline         DebugRouteLatencyWindow            `json:"baseline"`
	Current          DebugRouteLatencyWindow            `json:"current"`
	Sample           *DebugRouteLatencySample           `json:"sample,omitempty"`
	FasterSample     *DebugRouteLatencySample           `json:"faster_sample,omitempty"`
	BaselineSample   *DebugRouteLatencySample           `json:"baseline_sample,omitempty"`
	ColdStartSample  *DebugRouteLatencySample           `json:"cold_start_sample,omitempty"`
	StartupBreakdown *DebugRouteLatencyStartupBreakdown `json:"startup_breakdown,omitempty"`
}

// GetAppDebugRouteDiscovery reads ranked 5xx findings for the app's serving routes.
func (c *Client) GetAppDebugRouteDiscovery(ctx context.Context, slug, environment string, until time.Time) (DebugRouteDiscovery, error) {
	return c.getAppDebugRouteDiscovery(ctx, slug, environment, until, "", "", nil)
}

// GetAppDebugRouteLatencyDiscovery reads the largest verified p95 regression.
func (c *Client) GetAppDebugRouteLatencyDiscovery(ctx context.Context, slug, environment string, until time.Time) (DebugRouteDiscovery, error) {
	return c.getAppDebugRouteDiscovery(ctx, slug, environment, until, "latency", "", nil)
}

// GetAppDebugRouteStartupLatencyDiscovery ranks routes by p95 for the selected startup group.
func (c *Client) GetAppDebugRouteStartupLatencyDiscovery(ctx context.Context, slug, environment, startupGroup string, until time.Time) (DebugRouteDiscovery, error) {
	return c.getAppDebugRouteDiscovery(ctx, slug, environment, until, "latency", startupGroup, nil)
}

// GetAppDebugRouteLatencyComparison reads both windows for a single exact route.
func (c *Client) GetAppDebugRouteLatencyComparison(ctx context.Context, slug, environment string, route DebugRouteSelector, until time.Time) (DebugRouteDiscovery, error) {
	return c.getAppDebugRouteDiscovery(ctx, slug, environment, until, "latency", "", &route)
}

// GetAppDebugRouteStartupLatencyComparison compares one route and selects samples in the startup group.
func (c *Client) GetAppDebugRouteStartupLatencyComparison(ctx context.Context, slug, environment string, route DebugRouteSelector, startupGroup string, until time.Time) (DebugRouteDiscovery, error) {
	return c.getAppDebugRouteDiscovery(ctx, slug, environment, until, "latency", startupGroup, &route)
}

func (c *Client) getAppDebugRouteDiscovery(ctx context.Context, slug, environment string, until time.Time, signal, startupGroup string, route *DebugRouteSelector) (DebugRouteDiscovery, error) {
	q := url.Values{"until": {until.UTC().Format(time.RFC3339Nano)}}
	if environment != "" {
		q.Set("environment", environment)
	}
	if signal != "" {
		q.Set("signal", signal)
	}
	if startupGroup != "" {
		q.Set("startup_group", startupGroup)
	}
	if route != nil {
		q.Set("method", route.Method)
		q.Set("path", route.Path)
	}
	var out DebugRouteDiscovery
	err := c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/debug/requests/route-discovery?"+q.Encode(), nil, &out)
	return out, err
}
