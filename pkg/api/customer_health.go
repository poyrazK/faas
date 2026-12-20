package api

import "time"

// Customer health bands (ADR-20261220191127 §1).
const (
	CustomerHealthHealthy  = "healthy"
	CustomerHealthAtRisk   = "at_risk"
	CustomerHealthCritical = "critical"
	CustomerHealthUnknown  = "unknown"
)

// Customer health reason codes (ADR-20261220191127 §1). They are stable: the
// events carry them and owners match on them.
const (
	CustomerHealthReasonUsageDown      = "usage_down"
	CustomerHealthReasonErrorsWorse    = "errors_worse"
	CustomerHealthReasonOpenIssues     = "open_issues"
	CustomerHealthReasonLimitsHit      = "limits_hit"
	CustomerHealthReasonNegativeMargin = "negative_margin"
	CustomerHealthReasonOverdue        = "invoice_overdue"
	CustomerHealthReasonTrialEnding    = "trial_ending"
	CustomerHealthReasonSuspended      = "suspended"
)

// CustomerHealthReason is one signal that cost the score points. Observed is
// the value that triggered it (a percentage, a count or days), when it has
// one. Private marks a reason only the owner sees (negative margin).
type CustomerHealthReason struct {
	Code     string `json:"code"`
	Points   int    `json:"points"`
	Observed *int64 `json:"observed,omitempty"`
	Private  bool   `json:"private,omitempty"`
}

// CustomerHealth is one platform tenant's score and band with the reasons,
// largest first.
type CustomerHealth struct {
	Score      int                    `json:"score"`
	Band       string                 `json:"band"`
	Reasons    []CustomerHealthReason `json:"reasons"`
	ComputedAt *time.Time             `json:"computed_at,omitempty"`
}

// CustomerHealthBand is the band of a score.
func CustomerHealthBand(score int) string {
	switch {
	case score < CustomerHealthCriticalBelow:
		return CustomerHealthCritical
	case score < CustomerHealthAtRiskBelow:
		return CustomerHealthAtRisk
	default:
		return CustomerHealthHealthy
	}
}
