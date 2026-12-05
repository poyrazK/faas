package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// CanaryImpactMinutes bounds both the settled comparison and its timing drill-down.
const CanaryImpactMinutes = 30

type CanaryImpactRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

type CanaryImpactRoute struct {
	Route                  string                    `json:"route"`
	Method                 string                    `json:"method"`
	Status                 string                    `json:"status"`
	ObservedCanaryRequests int64                     `json:"observed_canary_requests"`
	Canary                 ExecutionPathHistoryStats `json:"canary"`
	Stable                 ExecutionPathHistoryStats `json:"stable"`
	MatchedMinutes         []time.Time               `json:"matched_minutes"`
	Expected               *CanaryImpactRange        `json:"expected,omitempty"`
	Impact                 *CanaryImpactRange        `json:"impact,omitempty"`
}

// CanaryImpactResponse is advisory evidence from one active production canary
// step. Expected breaches apply each matched minute's stable rate to the
// canary requests in that minute.
type CanaryImpactResponse struct {
	Status             string              `json:"status"`
	CanaryDeploymentID string              `json:"canary_deployment_id"`
	StableDeploymentID string              `json:"stable_deployment_id,omitempty"`
	From               *time.Time          `json:"from,omitempty"`
	Until              *time.Time          `json:"until,omitempty"`
	BudgetMS           int                 `json:"budget_ms"`
	MinimumRequests    int64               `json:"minimum_requests"`
	MoreRoutes         bool                `json:"more_routes"`
	Routes             []CanaryImpactRoute `json:"routes"`
}

// GetCanaryImpact compares a production canary with its concurrent stable
// deployment. A zero budget selects the API default.
func (c *Client) GetCanaryImpact(ctx context.Context, slug, deploymentID string, budgetMS int) (CanaryImpactResponse, error) {
	var out CanaryImpactResponse
	path := "/v1/apps/" + url.PathEscape(slug) + "/route-health/deployments/" + url.PathEscape(deploymentID) + "/impact"
	if budgetMS != 0 {
		path += "?budget_ms=" + strconv.Itoa(budgetMS)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// RouteHealthCanaryImpactEvidence retains the advisory comparison sampled
// when a decision was written. Minute offsets are relative to From.
type RouteHealthCanaryImpactEvidence struct {
	Status             string                         `json:"status"`
	CanaryDeploymentID string                         `json:"canary_deployment_id"`
	StableDeploymentID string                         `json:"stable_deployment_id,omitempty"`
	From               *time.Time                     `json:"from,omitempty"`
	Until              *time.Time                     `json:"until,omitempty"`
	MinimumRequests    int64                          `json:"minimum_requests"`
	Routes             []RouteHealthCanaryImpactRoute `json:"routes"`
}

type RouteHealthCanaryImpactRoute struct {
	Method                 string             `json:"method"`
	Path                   string             `json:"path"`
	BudgetMS               int64              `json:"budget_ms"`
	Status                 string             `json:"status"`
	ObservedCanaryRequests int64              `json:"observed_canary_requests"`
	MatchedCanaryRequests  int64              `json:"matched_canary_requests"`
	MatchedStableRequests  int64              `json:"matched_stable_requests"`
	MatchedMinuteOffsets   []int              `json:"matched_minute_offsets"`
	Expected               *CanaryImpactRange `json:"expected,omitempty"`
	Impact                 *CanaryImpactRange `json:"impact,omitempty"`
}
