package api

import "time"

// Upgrade signals (ADR-20261223121500): what a customer was refused because
// it had reached what it bought.

// CustomerEventUpgradeSignal is published on CustomerEventSource.
const CustomerEventUpgradeSignal = "customer.upgrade_signal"

// Kinds of refusal in a CustomerUpgradeReason.
const (
	CustomerUpgradeFeature        = "feature"
	CustomerUpgradeRequestsMinute = "requests_minute"
	CustomerUpgradeRequestsDay    = "requests_day"
	CustomerUpgradeAITokens       = "ai_tokens"
	CustomerUpgradeAICost         = "ai_cost"
	CustomerUpgradeSpendCap       = "spend_cap"
)

// CustomerUpgradeSummary sums a customer's refusals in the last
// UpgradeSignalWindowDays UTC days, today included. Signal: they repeated
// enough to say the customer wants more than its plan (§3).
type CustomerUpgradeSummary struct {
	Signal   bool  `json:"signal"`
	Refusals int64 `json:"refusals"`
	// Days counts the UTC days with a refusal.
	Days          int        `json:"days"`
	LastRefusedAt *time.Time `json:"last_refused_at,omitempty"`
}

// CustomerUpgradeReason is one limit the customer reached. An AI limit
// counts once per integration and day. A request that lacked several
// features counts once in the summary and under each feature here.
type CustomerUpgradeReason struct {
	Kind string `json:"kind"`
	// Feature is the key of the locked feature when Kind is
	// CustomerUpgradeFeature.
	Feature  string `json:"feature,omitempty"`
	Refusals int64  `json:"refusals"`
	Days     int    `json:"days"`
	// Limit, OwnLimit and DefaultLimit describe the limit for the plan
	// suggestion (state.PlatformTenantRefusal); not part of the response.
	Limit        int64 `json:"-"`
	OwnLimit     bool  `json:"-"`
	DefaultLimit int64 `json:"-"`
}

// CustomerUpgradePlan is the smallest self-serve plan that would have
// allowed what the customer was refused.
type CustomerUpgradePlan struct {
	PlanID string `json:"plan_id"`
	Name   string `json:"name"`
}

// CustomerUpgradeSignal is the Customer 360 part: the summary, its reasons
// (most refusals first) and the plan that would help. SuggestedPlan is null
// when no self-serve plan would.
type CustomerUpgradeSignal struct {
	CustomerUpgradeSummary
	Reasons       []CustomerUpgradeReason `json:"reasons"`
	SuggestedPlan *CustomerUpgradePlan    `json:"suggested_plan"`
}

// CustomerUpgradeSignalEvent is the data of customer.upgrade_signal: IDs and
// codes, never a name. Kinds and Features are most refusals first;
// SuggestedPlanID is empty when no self-serve plan would help.
type CustomerUpgradeSignalEvent struct {
	TenantID        string   `json:"tenant_id"`
	Refusals        int64    `json:"refusals"`
	Days            int      `json:"days"`
	Kinds           []string `json:"kinds"`
	Features        []string `json:"features"`
	SuggestedPlanID string   `json:"suggested_plan_id"`
}
