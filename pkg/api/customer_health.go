package api

import (
	"context"
	"time"
)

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

// Customer health events (ADR-20261220191127 §3) on CustomerEventSource.
// Their data carries the tenant ID, scores, bands and reason codes, never a
// name or email.
const (
	CustomerEventSource            = "gregale.customers"
	CustomerEventHealthBandChanged = "customer.health_band_changed"
	CustomerEventHealthDropped     = "customer.health_dropped"
)

// CustomerHealthBandChangedEvent is the data of customer.health_band_changed.
type CustomerHealthBandChangedEvent struct {
	TenantID     string   `json:"tenant_id"`
	Band         string   `json:"band"`
	PreviousBand string   `json:"previous_band"`
	Score        int      `json:"score"`
	Reasons      []string `json:"reasons"`
}

// CustomerHealthDroppedEvent is the data of customer.health_dropped: Score is
// at least CustomerHealthDropPoints below FromScore, the highest daily point
// of the last CustomerHealthDropWindow.
type CustomerHealthDroppedEvent struct {
	TenantID  string   `json:"tenant_id"`
	Score     int      `json:"score"`
	FromScore int      `json:"from_score"`
	Reasons   []string `json:"reasons"`
}

// CustomerHealthReasonCodes lists h's reason codes in order.
func CustomerHealthReasonCodes(h CustomerHealth) []string {
	out := make([]string, 0, len(h.Reasons))
	for _, r := range h.Reasons {
		out = append(out, r.Code)
	}
	return out
}

// CustomerHealthSummary is a score and its band, without reasons.
type CustomerHealthSummary struct {
	Score int    `json:"score"`
	Band  string `json:"band"`
}

// CustomerHealthPoint is the score of one UTC day (YYYY-MM-DD).
type CustomerHealthPoint struct {
	Day   string `json:"day"`
	Score int    `json:"score"`
	Band  string `json:"band"`
}

// Customer360HealthScore is the owner's view of a customer's health: every
// reason, negative margin included, and the daily points of the last
// CustomerHealthHistoryDays, oldest first. A customer the hourly pass has
// not scored yet has band unknown, score CustomerHealthMax and no reasons.
type Customer360HealthScore struct {
	CustomerHealth
	Trend []CustomerHealthPoint `json:"trend"`
}

// PlatformTenantSelfHealthResponse is a tenant's own health score
// (GET /v1/platform-tenant-self/health): the owner's negative-margin signal
// is neither counted nor listed. A tenant not scored yet has band unknown.
type PlatformTenantSelfHealthResponse struct {
	TenantID string `json:"tenant_id"`
	CustomerHealth
}

// GetPlatformTenantSelfHealth reads the tenant token's own health score.
func (c *Client) GetPlatformTenantSelfHealth(ctx context.Context) (PlatformTenantSelfHealthResponse, error) {
	var out PlatformTenantSelfHealthResponse
	return out, c.do(ctx, "GET", "/v1/platform-tenant-self/health", nil, &out)
}
