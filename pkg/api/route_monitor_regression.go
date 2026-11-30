package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// RouteMonitorRegressionShadow is a silent comparison of settled request
// windows for the current production deployment and monitor revision.
type RouteMonitorRegressionShadow struct {
	DeploymentID string                           `json:"deployment_id"`
	Revision     int64                            `json:"revision"`
	EvaluatedAt  time.Time                        `json:"evaluated_at"`
	WindowUntil  time.Time                        `json:"window_until"`
	Status       string                           `json:"status"`
	ScoredRoutes int                              `json:"scored_routes"`
	Incidents    []RouteMonitorRegressionIncident `json:"incidents"`
}

type RouteMonitorRegressionWindow struct {
	From      time.Time `json:"from"`
	Until     time.Time `json:"until"`
	Requests  int64     `json:"requests"`
	BreachMin int64     `json:"breach_min"`
	BreachMax int64     `json:"breach_max"`
}

type RouteMonitorRegressionIncident struct {
	BaselineDeploymentID string                       `json:"baseline_deployment_id,omitempty"`
	ID                   string                       `json:"id"`
	Method               string                       `json:"method"`
	Path                 string                       `json:"path"`
	BudgetMS             int64                        `json:"budget_ms"`
	Status               string                       `json:"status"`
	OpenedAt             time.Time                    `json:"opened_at"`
	Baseline             RouteMonitorRegressionWindow `json:"baseline"`
	Current              RouteMonitorRegressionWindow `json:"current"`
	ExpectedMin          float64                      `json:"expected_min"`
	ExpectedMax          float64                      `json:"expected_max"`
	ExcessMin            float64                      `json:"excess_min"`
	ExcessMax            float64                      `json:"excess_max"`
}

const (
	WorkspaceRouteRegressionsLimit           = 25
	WorkspaceRouteRegressionHistoryMaxOffset = 100_000
)

type WorkspaceRouteRegression struct {
	App            string                          `json:"app"`
	DeploymentID   string                          `json:"deployment_id"`
	Incident       RouteMonitorRegressionIncident  `json:"incident"`
	Outcome        string                          `json:"outcome,omitempty"`
	UpdatedAt      *time.Time                      `json:"updated_at,omitempty"`
	Rollback       *RouteRegressionRollback        `json:"rollback,omitempty"`
	CustomerImpact *RouteRegressionCustomerSummary `json:"customer_impact,omitempty"`
}

type WorkspaceRouteRegressionsResponse struct {
	Findings []WorkspaceRouteRegression `json:"findings"`
	More     bool                       `json:"more"`
}

// ListWorkspaceRouteRegressions returns recent open findings from the production route monitoring pilot.
func (c *Client) ListWorkspaceRouteRegressions(ctx context.Context, org, project string) (WorkspaceRouteRegressionsResponse, error) {
	return c.workspaceRouteRegressions(ctx, org, project, nil)
}

type WorkspaceRouteRegressionHistoryQuery struct {
	App, Route, Release, Outcome string
	AffectedRelease              string
	Offset                       int
}

// ListWorkspaceRouteRegressionHistory returns retained incidents ordered by
// unresolved impact, followed by the latest archived outcomes.
func (c *Client) ListWorkspaceRouteRegressionHistory(ctx context.Context, org, project string, filters WorkspaceRouteRegressionHistoryQuery) (WorkspaceRouteRegressionsResponse, error) {
	query := url.Values{"view": {"history"}}
	for key, value := range map[string]string{"app": filters.App, "route": filters.Route, "release": filters.Release, "outcome": filters.Outcome, "affected_release": filters.AffectedRelease} {
		if value != "" {
			query.Set(key, value)
		}
	}
	if filters.Offset != 0 {
		query.Set("offset", strconv.Itoa(filters.Offset))
	}
	return c.workspaceRouteRegressions(ctx, org, project, query)
}

func (c *Client) workspaceRouteRegressions(ctx context.Context, org, project string, query url.Values) (WorkspaceRouteRegressionsResponse, error) {
	var out WorkspaceRouteRegressionsResponse
	path := "/v1/analytics/route-regressions"
	if query == nil {
		query = url.Values{}
	}
	if org != "" {
		query.Set("org", org)
	}
	if project != "" {
		query.Set("project", project)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}
