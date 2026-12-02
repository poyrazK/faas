package api

import (
	"context"
	"net/url"
	"time"
)

// RouteRegressionEvidence preserves a monitor finding independently of its
// source telemetry and the currently serving release.
type RouteRegressionEvidence struct {
	DeploymentID           string                         `json:"deployment_id"`
	First                  RouteRegressionSnapshot        `json:"first"`
	Updates                []RouteRegressionSnapshot      `json:"updates"`
	SupersededAt           *time.Time                     `json:"superseded_at,omitempty"`
	SupersededByDeployment string                         `json:"superseded_by_deployment_id,omitempty"`
	Rollback               *RouteRegressionRollback       `json:"rollback,omitempty"`
	CustomerImpact         *RouteRegressionCustomerImpact `json:"customer_impact,omitempty"`
}

// RouteRegressionRollback verifies one completed traffic cutover against the
// opening incident's baseline. Confirmed route comparisons stay immutable.
type RouteRegressionRollback struct {
	OperationID     string                             `json:"operation_id"`
	DeploymentID    string                             `json:"deployment_id"`
	CutoverAt       time.Time                          `json:"cutover_at"`
	From            time.Time                          `json:"from"`
	Until           time.Time                          `json:"until"`
	Status          string                             `json:"status"`
	Reason          string                             `json:"reason,omitempty"`
	CheckedAt       *time.Time                         `json:"checked_at,omitempty"`
	Comparison      *RouteRegressionRollbackComparison `json:"comparison,omitempty"`
	FollowUpPending bool                               `json:"follow_up_pending,omitempty"`
	Checks          []RouteRegressionRollbackCheck     `json:"checks,omitempty"`
}

// RouteRegressionRollbackCheck stores the bounds and outcome observed at one
// verification attempt. Missing request counts indicate an interrupted check.
type RouteRegressionRollbackCheck struct {
	Until            *time.Time                       `json:"until,omitempty"`
	CheckedAt        time.Time                        `json:"checked_at"`
	Status           string                           `json:"status"`
	Reason           string                           `json:"reason,omitempty"`
	Requests         *int64                           `json:"requests,omitempty"`
	CustomerRecovery *RouteRegressionCustomerRecovery `json:"customer_recovery,omitempty"`
}

type RouteRegressionRollbackComparison struct {
	Impact *RouteRegressionImpact       `json:"impact,omitempty"`
	Window RouteMonitorRegressionWindow `json:"window"`
	Paths  []RouteRegressionPathSample  `json:"paths,omitempty"`
}

type RouteRegressionImpact struct {
	ExpectedMin float64 `json:"expected_min"`
	ExpectedMax float64 `json:"expected_max"`
	ExcessMin   float64 `json:"excess_min"`
	ExcessMax   float64 `json:"excess_max"`
}

type RouteRegressionSnapshot struct {
	SavedAt       time.Time                      `json:"saved_at"`
	Incident      RouteMonitorRegressionIncident `json:"incident"`
	BaselinePaths []RouteRegressionPathSample    `json:"baseline_paths,omitempty"`
	CurrentPaths  []RouteRegressionPathSample    `json:"current_paths,omitempty"`
}

type RouteRegressionPathSample struct {
	Path       string `json:"path"`
	Requests   int64  `json:"requests"`
	OverBudget int64  `json:"over_budget"`
}

func RouteRegressionDashboardPath(slug, incident string) string {
	query := url.Values{"tab": {"Metrics"}, "inspect": {"p95"}, "inspectApp": {slug}, "inspectRegression": {incident}}
	return "/dashboard/apps/" + url.PathEscape(slug) + "?" + query.Encode()
}

func (c *Client) GetRouteRegressionEvidence(ctx context.Context, slug, incident string) (RouteRegressionEvidence, error) {
	return c.GetRouteRegressionEvidenceWithOptions(ctx, slug, incident, RouteMonitorReadOptions{})
}

func (c *Client) GetRouteRegressionEvidenceWithOptions(ctx context.Context, slug, incident string, opts RouteMonitorReadOptions) (RouteRegressionEvidence, error) {
	var out RouteRegressionEvidence
	path := "/v1/apps/" + url.PathEscape(slug) + "/route-monitor/regressions/" + url.PathEscape(incident)
	if opts.CustomerDetails {
		path += "?customer_details=true"
	}
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}
