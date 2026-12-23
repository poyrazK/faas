package api

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// DebugRouteSelector identifies an exact method and normalized telemetry path.
type DebugRouteSelector struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

func (s DebugRouteSelector) Valid() bool {
	switch s.Method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
	default:
		return false
	}
	return len(s.Path) <= RouteHealthMaxPathBytes && strings.HasPrefix(s.Path, "/") &&
		!strings.ContainsAny(s.Path, "?#*\\") && strings.IndexFunc(s.Path, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) < 0
}

// DebugRouteRecoveryWindowEnd returns the latest closed telemetry minute
// after the route evidence ingestion allowance.
func DebugRouteRecoveryWindowEnd(now time.Time) time.Time {
	return now.UTC().Add(-RouteHealthIngestionLag).Truncate(time.Minute)
}

// DebugRouteClientWindowDelay lets the server close the minute even when the
// client's clock is ahead within the app-health clock-skew allowance.
const DebugRouteClientWindowDelay = RouteHealthIngestionLag + AppHealthClockSkewAllowance

// DebugRouteClientWindowEnd selects a closed window for automatic client reads.
func DebugRouteClientWindowEnd(now time.Time) time.Time {
	return DebugRouteRecoveryWindowEnd(now.Add(-AppHealthClockSkewAllowance))
}

type DebugRouteRecoveryExample struct {
	RequestID    string    `json:"request_id"`
	DeploymentID string    `json:"deployment_id"`
	Status       int       `json:"status"`
	ReceivedAt   time.Time `json:"received_at"`
}

// DebugRouteSuccessfulSample identifies one retained 2xx and the exact 5xx
// used to select it on the same release.
type DebugRouteSuccessfulSample struct {
	FailureRequestID string    `json:"failure_request_id"`
	RequestID        string    `json:"request_id"`
	DeploymentID     string    `json:"deployment_id"`
	Status           int       `json:"status"`
	ReceivedAt       time.Time `json:"received_at"`
}

type DebugRouteRecoveryOptions struct {
	CompareRollout bool
	CompareSuccess bool
	IncludeRuntime bool
	Signal         string
	StartupGroup   string
	WindowMinutes  int
}

const DebugRouteFailureSampleLimit = 5

// DebugRouteRuntimeEvent is a terminal scheduler observation for an instance
// represented in the route's bounded request sample. It contains no audit body.
type DebugRouteRuntimeEvent struct {
	At           time.Time `json:"at"`
	Kind         string    `json:"kind"`
	AppID        string    `json:"app_id"`
	DeploymentID string    `json:"deployment_id"`
	InstanceID   string    `json:"instance_id"`
	PeakMB       int       `json:"peak_mb,omitempty"`
	PlanMB       int       `json:"plan_mb,omitempty"`
}

// DebugRouteRecoveryMaxWindow bounds extended post-change observations.
const DebugRouteRecoveryMaxWindow = 30 * time.Minute

func ValidDebugRouteRecoveryWindowMinutes(minutes int) bool {
	step := int(AppHealthMetricsWindow / time.Minute)
	return minutes >= step && minutes <= int(DebugRouteRecoveryMaxWindow/time.Minute) && minutes%step == 0
}

// DebugRouteRolloutLookback bounds the rollout history used in a route bundle.
const DebugRouteRolloutLookback = time.Hour

type DebugRouteRolloutWindow struct {
	WindowStart  time.Time `json:"window_start"`
	WindowEnd    time.Time `json:"window_end"`
	DeploymentID string    `json:"deployment_id,omitempty"`
	RequestCount int64     `json:"request_count"`
	ServerErrors int64     `json:"server_errors"`
}

// DebugRouteRolloutComparison records the observed windows around a completed rollout.
type DebugRouteRolloutComparison struct {
	Reason       string                   `json:"reason,omitempty"`
	StartedAt    *time.Time               `json:"started_at,omitempty"`
	CompletedAt  *time.Time               `json:"completed_at,omitempty"`
	DeploymentID string                   `json:"deployment_id,omitempty"`
	Before       *DebugRouteRolloutWindow `json:"before,omitempty"`
	After        *DebugRouteRolloutWindow `json:"after,omitempty"`
}

// DebugRouteRolloutWindowBounds excludes every minute bucket that may
// overlap a traffic transition, including the active canary period.
func DebugRouteRolloutWindowBounds(started, completed time.Time) (beforeEnd, afterStart time.Time) {
	beforeEnd = started.UTC().Truncate(time.Minute)
	afterStart = completed.UTC().Truncate(time.Minute)
	if afterStart.Before(completed) {
		afterStart = afterStart.Add(time.Minute)
	}
	return beforeEnd, afterStart
}

// DebugRouteRecoveryEvidence describes passive request telemetry for one route
// and one closed window on the scope's serving releases.
type DebugRouteRecoveryEvidence struct {
	AppID                string                       `json:"app_id"`
	Scope                string                       `json:"scope"`
	ProjectID            string                       `json:"project_id,omitempty"`
	EnvironmentID        string                       `json:"environment_id,omitempty"`
	Route                DebugRouteSelector           `json:"route"`
	WindowStart          time.Time                    `json:"window_start"`
	WindowEnd            time.Time                    `json:"window_end"`
	ServingDeploymentIDs []string                     `json:"serving_deployment_ids"`
	Coverage             string                       `json:"coverage"`
	Reason               string                       `json:"reason,omitempty"`
	RequestCount         int64                        `json:"request_count"`
	ServerErrors         int64                        `json:"server_errors"`
	Example              *DebugRouteRecoveryExample   `json:"example,omitempty"`
	FailureSamples       []DebugRouteRecoveryExample  `json:"failure_samples,omitempty"`
	RolloutComparison    *DebugRouteRolloutComparison `json:"rollout_comparison,omitempty"`
	SuccessfulSample     *DebugRouteSuccessfulSample  `json:"successful_sample,omitempty"`
	RuntimeEvents        []DebugRouteRuntimeEvent     `json:"runtime_events,omitempty"`
	// RuntimeEventsUnavailable is true when runtime events were requested
	// but could not be read. An empty list then does not mean "none".
	RuntimeEventsUnavailable bool                             `json:"runtime_events_unavailable,omitempty"`
	Latency                  *DebugRouteLatencyWindow         `json:"latency,omitempty"`
	LatencySample            *DebugRouteLatencySample         `json:"latency_sample,omitempty"`
	StartupBreakdown         *DebugRouteLatencyStartupWindow  `json:"startup_breakdown,omitempty"`
	StartupSamples           *DebugRouteLatencyStartupSamples `json:"startup_samples,omitempty"`
	StartupGroup             string                           `json:"startup_group,omitempty"`
	StartupComparisonSample  *DebugRouteLatencySample         `json:"startup_comparison_sample,omitempty"`
}

// DebugRouteLatencyStartupSamples holds individual requests from the slow tail of each startup group.
type DebugRouteLatencyStartupSamples struct {
	Warm      *DebugRouteLatencySample `json:"warm,omitempty"`
	ColdStart *DebugRouteLatencySample `json:"cold_start,omitempty"`
}

// GetAppDebugRouteRecovery reads a single closed window of route evidence.
func (c *Client) GetAppDebugRouteRecovery(ctx context.Context, slug, environment string, route DebugRouteSelector, until time.Time) (DebugRouteRecoveryEvidence, error) {
	return c.GetAppDebugRouteRecoveryWithOptions(ctx, slug, environment, route, until, DebugRouteRecoveryOptions{})
}

// GetAppDebugRouteRecoveryWithRollout also asks for an observed rollout comparison.
func (c *Client) GetAppDebugRouteRecoveryWithRollout(ctx context.Context, slug, environment string, route DebugRouteSelector, until time.Time) (DebugRouteRecoveryEvidence, error) {
	return c.GetAppDebugRouteRecoveryWithOptions(ctx, slug, environment, route, until, DebugRouteRecoveryOptions{CompareRollout: true})
}

// GetAppDebugRouteRecoveryWithOptions includes selected comparison evidence.
func (c *Client) GetAppDebugRouteRecoveryWithOptions(ctx context.Context, slug, environment string, route DebugRouteSelector, until time.Time, opts DebugRouteRecoveryOptions) (DebugRouteRecoveryEvidence, error) {
	q := url.Values{"method": {route.Method}, "path": {route.Path}, "until": {until.UTC().Format(time.RFC3339Nano)}}
	if environment != "" {
		q.Set("environment", environment)
	}
	if opts.CompareRollout {
		q.Set("compare_rollout", "true")
	}
	if opts.CompareSuccess {
		q.Set("compare_success", "true")
	}
	if opts.IncludeRuntime {
		q.Set("include_runtime", "true")
	}
	if opts.Signal != "" {
		q.Set("signal", opts.Signal)
	}
	if opts.StartupGroup != "" {
		q.Set("startup_group", opts.StartupGroup)
	}
	if opts.WindowMinutes != 0 {
		q.Set("window_minutes", strconv.Itoa(opts.WindowMinutes))
	}
	var out DebugRouteRecoveryEvidence
	err := c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/debug/requests/route-recovery?"+q.Encode(), nil, &out)
	return out, err
}
