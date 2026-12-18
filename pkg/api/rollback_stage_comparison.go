package api

import "time"

// RollbackStageComparison describes the traffic observed for both deployments
// during one confirmed progressive split.
type RollbackStageComparison struct {
	RouteGeneration int64                     `json:"route_generation"`
	ObserveAfter    time.Time                 `json:"observe_after"`
	Status          string                    `json:"status"`
	Reason          string                    `json:"reason,omitempty"`
	Routes          []RollbackRouteComparison `json:"routes,omitempty"`
}

type RollbackRouteComparison struct {
	Method  string                     `json:"method"`
	Path    string                     `json:"path"`
	Windows []RollbackComparisonWindow `json:"windows"`
}

type RollbackComparisonWindow struct {
	Start         time.Time                 `json:"start"`
	End           time.Time                 `json:"end"`
	Target        RollbackComparisonMetrics `json:"target"`
	Predecessor   RollbackComparisonMetrics `json:"predecessor"`
	ErrorStatus   string                    `json:"error_status"`
	LatencyStatus string                    `json:"latency_status"`
}

type RollbackComparisonMetrics struct {
	Requests        int64    `json:"requests"`
	ServerErrors    int64    `json:"server_errors"`
	LatencyRequests int64    `json:"latency_requests"`
	HTTP5xxRatePct  *float64 `json:"http_5xx_rate_pct,omitempty"`
	P95LatencyMS    *float64 `json:"p95_latency_ms,omitempty"`
}
