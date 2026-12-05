package api

import "time"

// Operator WAF emergency rule report (ADR-20261202210153 amendment 2):
// GET /v1/admin/obs/waf-emergency. What each emergency rule matched across
// the fleet in a window, by action and app, with a hint per app from its
// sampled events, and how the in-path check itself fared. Operators read it
// before switching a rule from observe to block.

// Hints for one app's matches of one rule.
const (
	// EdgeWAFEmergencyHintLikelyAttack: most matches came from clients
	// flagged as scanners (many paths).
	EdgeWAFEmergencyHintLikelyAttack = "likely_attack"
	// EdgeWAFEmergencyHintPossibleFalsePositive: the matches look like the
	// app's real traffic: many clients on many networks, none dominant,
	// spread over hours, few scanners. Open the examples before blocking.
	EdgeWAFEmergencyHintPossibleFalsePositive = "possible_false_positive"
	// EdgeWAFEmergencyHintReview: neither; open the examples.
	EdgeWAFEmergencyHintReview = "review"
	// EdgeWAFEmergencyHintNoEvents: no sampled event to judge from.
	EdgeWAFEmergencyHintNoEvents = "no_events"
)

// ObsWAFEmergencyResponse is the report.
type ObsWAFEmergencyResponse struct {
	GeneratedAt time.Time `json:"generated_at"`
	Window      string    `json:"window"`
	// Source is observed, partial (Failed names the queries that failed),
	// unavailable or not_configured, as for the gateway traffic report.
	Source string   `json:"source"`
	Failed []string `json:"failed,omitempty"`
	// Version is the rule set version apid stores; the gateways' apply
	// receipts say which version each runs (`gregalectl config show`).
	Version int64                     `json:"version"`
	Checks  ObsWAFEmergencyChecks     `json:"checks"`
	Rules   []ObsWAFEmergencyRuleStat `json:"rules"`
}

// ObsWAFEmergencyChecks is the in-path check across every gateway.
type ObsWAFEmergencyChecks struct {
	Clean   int64 `json:"clean"`
	Matched int64 `json:"matched"`
	Skipped int64 `json:"skipped"`
	Errors  int64 `json:"errors"`
	// Refused counts requests answered 429 because their client network
	// was over its share while a block rule applied (ADR-20261202210153
	// amendment 4).
	Refused int64 `json:"refused"`
	// SkippedBy counts skips by reason: budget, network_budget (refused
	// ones included), busy or account_share.
	SkippedBy map[string]int64 `json:"skipped_by"`
	// P95Ms is the check's p95 over the window, waits for a slot included.
	P95Ms float64 `json:"p95_ms"`
}

// ObsWAFEmergencyRuleStat is one rule's matches. Rules in the stored set
// come first in set order; a retired rule that still matched in the window
// follows with Mode "retired".
type ObsWAFEmergencyRuleStat struct {
	ID        string `json:"id"`
	Title     string `json:"title,omitempty"`
	Reference string `json:"reference,omitempty"`
	Mode      string `json:"mode"`
	Observed  int64  `json:"observed"`
	Blocked   int64  `json:"blocked"`
	// Apps is how many apps it matched; TopApps lists the ones it matched
	// most.
	Apps    int                      `json:"apps"`
	TopApps []ObsWAFEmergencyAppStat `json:"top_apps"`
}

// ObsWAFEmergencyAppStat is one rule's matches on one app.
type ObsWAFEmergencyAppStat struct {
	AppID     string `json:"app_id"`
	Slug      string `json:"slug,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	Matches   int64  `json:"matches"`
	// Excluded is true when the app excludes the rule now.
	Excluded bool `json:"excluded"`
	// Hint and HintReason judge the matches from the app's sampled events
	// in the window (Sampled of them): clients, networks, the busiest
	// client's share, scanners and the time they span.
	Hint             string `json:"hint"`
	HintReason       string `json:"hint_reason"`
	Sampled          int    `json:"sampled"`
	Clients          int    `json:"clients"`
	Networks         int    `json:"networks"`
	TopClientPercent int    `json:"top_client_percent"`
	ScannerPercent   int    `json:"scanner_percent"`
}
