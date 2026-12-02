package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// ExecutionPathHistoryStats summarizes the merged end-to-end latency
// histogram. A budget inside a bucket can produce a range of breach counts.
type ExecutionPathHistoryStats struct {
	Requests      int64 `json:"requests"`
	P95MS         *int  `json:"p95_ms,omitempty"`
	OverBudgetMin int64 `json:"over_budget_min"`
	OverBudgetMax int64 `json:"over_budget_max"`
}

type ExecutionPathHistoryCohort struct {
	Path string `json:"path"`
	ExecutionPathHistoryStats
}

type ExecutionPathHistoryWindow struct {
	From  time.Time                    `json:"from"`
	Until time.Time                    `json:"until"`
	Total ExecutionPathHistoryStats    `json:"total"`
	Paths []ExecutionPathHistoryCohort `json:"paths"`
	// PathRequests includes explicit unknown classifications. A mismatch
	// with Total.Requests means execution-path coverage is partial.
	PathRequests int64 `json:"path_requests"`
	// PathCoverageComplete checks each constituent hour, so shortages
	// and surpluses in different hours cannot hide one another.
	PathCoverageComplete bool `json:"path_coverage_complete"`
	// TelemetryComplete is checked for the two comparison windows.
	TelemetryComplete *bool `json:"telemetry_complete,omitempty"`
}

type ExecutionPathHistoryResponse struct {
	From              time.Time                    `json:"from"`
	Until             time.Time                    `json:"until"`
	FirstObservedHour *time.Time                   `json:"first_observed_hour,omitempty"`
	BudgetMS          int                          `json:"budget_ms"`
	Hours             []ExecutionPathHistoryWindow `json:"hours"`
	Previous          ExecutionPathHistoryWindow   `json:"previous"`
	Current           ExecutionPathHistoryWindow   `json:"current"`
}

// GetAppExecutionPathHistory reads up to seven days of settled hourly rollups
// for one exact route and HTTP method. A zero budget selects the API default.
func (c *Client) GetAppExecutionPathHistory(ctx context.Context, slug, route, method string, budgetMS int) (ExecutionPathHistoryResponse, error) {
	return c.GetAppExecutionPathHistoryAt(ctx, slug, route, method, budgetMS, time.Time{})
}

// GetAppExecutionPathHistoryAt pins the comparison to a settled hour.
// A zero end selects the latest settled hour.
func (c *Client) GetAppExecutionPathHistoryAt(ctx context.Context, slug, route, method string, budgetMS int, until time.Time) (ExecutionPathHistoryResponse, error) {
	var out ExecutionPathHistoryResponse
	query := url.Values{"route": {route}, "method": {method}}
	if budgetMS != 0 {
		query.Set("budget_ms", strconv.Itoa(budgetMS))
	}
	if !until.IsZero() {
		query.Set("until", until.UTC().Format(time.RFC3339Nano))
	}
	path := "/v1/apps/" + slug + "/analytics/execution-path-history?" + query.Encode()
	return out, c.do(ctx, "GET", path, nil, &out)
}
