package api

import "time"

// SlowRoute describes represented production requests for one app and route.
type SlowRoute struct {
	App                 string  `json:"app"`
	Route               string  `json:"route"`
	Method              string  `json:"method"`
	Requests            int64   `json:"requests"`
	OverBudget          int64   `json:"over_budget"`
	BreachRatePct       float64 `json:"breach_rate_pct"`
	OverBudgetAfterWake int64   `json:"over_budget_after_wake"`
	OverBudgetUnknown   int64   `json:"over_budget_unknown"`
	ObservedWakes       int64   `json:"observed_wakes"`
}

type SlowRoutesResponse struct {
	From                string                    `json:"from"`
	Until               string                    `json:"until"`
	WindowClamped       bool                      `json:"window_clamped"`
	BudgetMS            int                       `json:"budget_ms"`
	IngestionPending    bool                      `json:"ingestion_pending"`
	SampleTruncated     bool                      `json:"sample_truncated"`
	MoreRoutes          bool                      `json:"more_routes"`
	RepresentedRequests int64                     `json:"represented_requests"`
	Routes              []SlowRoute               `json:"routes"`
	RegressionImpact    *RegressionImpactResponse `json:"regression_impact,omitempty"`
}

// SlowRoutesOptions selects the active workspace, optional project and latency budget.
type SlowRoutesOptions struct {
	View     string
	Org      string
	Project  string
	Since    string
	Until    string
	BudgetMS int
}

// RegressionImpactRoute compares observed budget bounds with a traffic-adjusted
// baseline. Only routes with complete coverage can be scored.
type RegressionImpactRoute struct {
	App      string                    `json:"app"`
	Route    string                    `json:"route"`
	Method   string                    `json:"method"`
	Status   string                    `json:"status"`
	Previous ExecutionPathHistoryStats `json:"previous"`
	Current  ExecutionPathHistoryStats `json:"current"`
}

type RegressionImpactResponse struct {
	PreviousFrom          time.Time               `json:"previous_from"`
	CurrentFrom           time.Time               `json:"current_from"`
	Until                 time.Time               `json:"until"`
	ComparedRoutes        int64                   `json:"compared_routes"`
	InsufficientBaselines int64                   `json:"insufficient_baselines"`
	IncompleteTelemetry   int64                   `json:"incomplete_telemetry"`
	MoreRoutes            bool                    `json:"more_routes"`
	Routes                []RegressionImpactRoute `json:"routes"`
}
