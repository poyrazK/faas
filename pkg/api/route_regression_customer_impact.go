package api

import "time"

// RouteRegressionCustomerSummary contains counts only and is safe to put on
// workspace history rows. Opening counts are immutable after capture.
type RouteRegressionCustomerSummary struct {
	GroupBy             string                           `json:"group_by"`
	Status              string                           `json:"status"`
	Baseline            *RouteRegressionIdentityCoverage `json:"baseline,omitempty"`
	Affected            *RouteRegressionIdentityCoverage `json:"affected,omitempty"`
	ComparableCustomers int                              `json:"comparable_customers"`
	AffectedCustomers   int                              `json:"affected_customers"`
	DetailsTruncated    bool                             `json:"details_truncated,omitempty"`
	Recovery            *RouteRegressionCustomerRecovery `json:"recovery,omitempty"`
}

type RouteRegressionCustomerImpact struct {
	RouteRegressionCustomerSummary
	Customers []RouteRegressionCustomer `json:"customers,omitempty"`
}

type RouteRegressionIdentityCoverage struct {
	Requests           int64 `json:"requests"`
	AttributedRequests int64 `json:"attributed_requests"`
}

type RouteRegressionCustomerRecovery struct {
	Recovered     int                              `json:"recovered"`
	StillAffected int                              `json:"still_affected"`
	Unverified    int                              `json:"unverified"`
	Coverage      *RouteRegressionIdentityCoverage `json:"coverage,omitempty"`
	Reason        string                           `json:"reason,omitempty"`
}

type RouteRegressionCustomer struct {
	CustomerID     string                         `json:"customer_id"`
	Baseline       RouteRegressionCustomerSample  `json:"baseline"`
	Affected       RouteRegressionCustomerSample  `json:"affected"`
	Rollback       *RouteRegressionCustomerSample `json:"rollback,omitempty"`
	RollbackStatus string                         `json:"rollback_status,omitempty"`
	RollbackUntil  *time.Time                     `json:"rollback_until,omitempty"`
}

type RouteRegressionCustomerSample struct {
	Requests  int64 `json:"requests"`
	BreachMin int64 `json:"breach_min"`
	BreachMax int64 `json:"breach_max"`
}
