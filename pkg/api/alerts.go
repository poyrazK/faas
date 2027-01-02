package api

// Alert-rule DTOs (issue #396, ADR-045). Plaintext webhook_secret only
// appears in CreateAlertRuleRequest and UpdateAlertRuleRequest; the
// response shape (AlertRuleResponse) carries a masked constant
// (AlertRuleWebhookSecretMasked) — same posture as pkg/api/secrets.go
// for app secrets.
//
// Naming mirrors the cron resource shape (pkg/api/dto.go:253-276) so
// the CLI (cmd/faas) and the dashboard can use the same JSON tags
// verbatim. UpdateAlertRuleRequest uses pointer-everything optionals
// for the partial-update pattern (mirrors UpdateCronRequest and
// state.UpdateAlertRuleParams).
//
// Closed-set vocabularies (metric / comparison / window_spec /
// failure_source / state) are typed as plain strings here so the DTO
// file can stay in pkg/api without dragging the pkg/state dependency
// into the cycle. The handler in cmd/apid validates each field against
// the corresponding state.* closed set and rejects drift with 400
// ErrAlertRuleInvalid. Mirrors the pattern at pkg/api/dto.go where
// CronResponse carries app_id as a plain string and the handler does
// the FK lookup.

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/safetext"
)

// AlertRuleWebhookSecretMaxBytes bounds the plaintext webhook_secret
// the customer may submit on create / update. 256 is generous: the
// underlying HMAC-SHA256 only needs 32 bytes, but customers paste
// longer strings from their secret managers and the rotate-secret
// endpoint mints a 32-byte value that base64-encodes to 44 bytes.
// 256 leaves headroom for the future "key=<base64>" encoding and
// rejects accidental megabyte uploads.
const AlertRuleWebhookSecretMaxBytes = 256

// AlertRuleWebhookSecretMasked is the literal returned in every
// response shape that carries the webhook_secret field. Never echo
// the plaintext back to the customer — same posture as
// pkg/api/secrets.go (AppSecretResponse omits value).
const AlertRuleWebhookSecretMasked = "***"

// AlertRuleDefaultCooldownMinutes is the cooldown applied when the
// caller omits the field. 15 min matches the public spec (§4.4):
// short enough that an actual incident isn't missed, long enough that
// a flapping metric doesn't spam the customer's endpoint.
const AlertRuleDefaultCooldownMinutes = 15

// AlertEvaluationDefaultInterval is the default meterd rule-check cadence.
const AlertEvaluationDefaultInterval = time.Minute

// AlertRuleCooldownMinMinutes / AlertRuleCooldownMaxMinutes bound the
// closed band for cooldown_minutes on both create and update.
// Mirrors the DB CHECK constraint on alert_rules.cooldown_minutes.
const (
	AlertRuleCooldownMinMinutes = 5
	AlertRuleCooldownMaxMinutes = 1440
)

// AlertRuleNameMaxChars is the alert_rules.name column upper
// bound expressed in CHARACTERS (Unicode code points). Mirrors
// the alert_rules_name_len_chk DB constraint at
// migrations/00062_alert_rules.sql:84-86 (`char_length(name)
// between 1 and 64`). Used by enableAlertPreset to clamp the
// derived "<preset display_name> (<app slug>)" name so the
// catalog-side display_name can't blow past the DB cap. The
// enforcement is rune-aware (NOT byte-aware) so a multi-byte
// slug like "küche-app" doesn't get cut mid-codepoint — a
// naive `len(s) > 64; s = s[:64]` slice would land on an
// invalid-UTF-8 boundary that Postgres rejects with SQLSTATE
// 22021 at INSERT time.
const AlertRuleNameMaxChars = 64

// TruncateRunes returns s clipped to at most maxRunes Unicode
// code points. Safe against multi-byte boundaries: the cut
// always lands on a rune boundary so the result is valid UTF-8
// even when the input contains code points outside ASCII. Used
// by the alert-preset enable path to clamp the derived rule
// name against AlertRuleNameMaxChars.
//
// Delegates to safetext, which generalized this function's insight to the
// whole codebase. Kept as an alias because it is part of pkg/api's surface;
// new call sites should use safetext directly. safetext.TruncateRunes also
// sanitizes invalid UTF-8 and NUL in the input, which this never did — a
// strict improvement for every caller.
func TruncateRunes(s string, maxRunes int) string {
	return safetext.TruncateRunes(s, maxRunes)
}

// AllowedAlertRuleMetrics is the closed set for the `metric` field.
// Must match state.AlertMetric's enumerated values byte-for-byte;
// the handler validates membership before persisting.
//
// Kept in pkg/api (not pkg/state) so this DTO file stays free of the
// pkg/api ↔ pkg/state import cycle — same precedent as the
// pkg/api/dto.go cron block (precedent: PR #327 review).
//
// Issue #1233 / ADR-123 — extended from 7 to 12 metrics for the alert
// preset catalog (api_up, account_spend_eur, deployment_failed,
// cert_expiry_seconds, queue_depth). The DB CHECK constraint on
// alert_rules.metric mirrors this list — see migrations/00349.
// Issue #1395 B3 adds three durable observability metrics backed by
// app_errors, request_telemetry, and usage_daily.
// MCP task-age alerting reads the starter's latest fresh app custom gauge;
// metrics-stale alerting detects missing, expired, or invalid task gauges and,
// for min=0 worker apps, the dedicated observer heartbeat.
var AllowedAlertRuleMetrics = []string{
	MetricMCPProtocolErrorRate, MetricMCPProtocolP95,
	AlertMetricRouteInsightsDetected,
	AlertMetricRouteMonitorIncidents, AlertMetricRouteHealthHolds,
	AlertMetricAIBudgetAlerts,
	AlertMetricNegativeMarginCustomers,
	AlertMetricSandboxRefusedConnections,
	AlertMetricOOMKills,
	AlertMetricBootFailures, AlertMetricJobFailures, AlertMetricCronMissedRuns,
	AlertMetricAgentRunFailures, AlertMetricAgentMissedRuns, AlertMetricAgentRunLoops, AlertMetricAgentRunSpend, AlertMetricAgentRunScore,
	AlertMetricCacheMemoryUsedPct, AlertMetricCacheEvictedKeys, AlertMetricCacheResets,
	"event_recovery_notification_admission_overdue_jobs",
	"event_recovery_notification_admission_dead_jobs",
	"event_recovery_notification_admission_unknown_jobs",
	"event_recovery_notification_admission_no_receivers_jobs",
	"event_recovery_notification_execution_overdue_jobs",
	"event_recovery_notification_execution_dead_jobs",
	"event_recovery_notification_execution_unknown_jobs",
	"event_recovery_notification_execution_no_receivers_jobs",

	"event_retention_expiring_receipts",
	"event_storage_utilization_pct",
	"event_execution_dead_letters",
	"event_execution_dead_letter_rate_per_second",
	"event_handler_failure_pct",
	"event_completion_latency_p95_seconds",

	"event_recovery_stalled_jobs",
	"event_recovery_expiring_jobs",
	"event_recovery_execution_waiting_jobs",
	"event_recovery_execution_prolonged_wait_jobs",
	"event_recovery_execution_unknown_jobs",
	"event_recovery_execution_retention_risk_jobs",
	"event_recovery_capacity_wait_jobs",
	"event_pending_recipients",
	"event_oldest_pending_seconds",
	"event_retry_rate_per_second",
	"event_terminal_failure_pct",
	"event_routing_latency_p95_seconds",
	"event_paused_seconds",
	"event_drain_rate_per_second",
	"error_rate_pct",
	"latency_p50_ms",
	"latency_p95_ms",
	"latency_p99_ms",
	"cold_start_pct",
	"request_count",
	"failed_invocations",
	"api_up",
	"account_spend_eur",
	"deployment_failed",
	"cert_expiry_seconds",
	"cert_issuance_failed",
	"queue_depth",
	// ADR-20261018101500 amendment 2026-10-27: an app's durable queue.
	"queue_backlog",
	"queue_oldest_age_seconds",
	"pre_auth_target_threshold",
	"pre_auth_target_signal_gap_pct",
	"pre_auth_pressure",
	"edge_validation_failures",
	"edge_rejections",
	"edge_waf_detections",
	"workflow_failures",
	"workflow_schedule_quota_skips",
	"workflow_pending_age_seconds",
	"workflow_waiting_age_seconds",
	"workflow_due_age_seconds",
	// ADR-746: guest log lines classified as error / warn by vmmd.
	"log_error_lines",
	"log_warn_lines",
	// ADR-1192: edge-rule activity from the ADR-960 hourly hit counts.
	"edge_rule_hits",
	"edge_rule_log_hits",
	"edge_rule_activity",
	AlertMetricCacheRefreshWakes,

	"new_error_fingerprint",
	"cold_wake_rate_pct",
	"daily_cost_cents",
	"slo_burn_rate",
	// ADR-747: one customer SLO, named by slo_id.
	AlertRuleMetricSLOBudgetBurn,
	AlertRuleMetricSLOBudgetRemaining,
	// ADR-748: one synthetic check, named by synthetic_check_id.
	AlertRuleMetricSyntheticConsecutiveFailures,
	AlertRuleMetricSyntheticLatencyP95,
	// SAFE-RELEASES-OBS PR-B (issue #976 / ADR-122): 4 new
	// Prometheus-counter-backed tripwires for the canary/safedeploy
	// lifecycle. The actual firing happens in Prometheus against
	// the wire.OpsMetrics counters; the catalog entry exists so
	// customers see the presets in /dashboard/alerts and the
	// handler validates the rule.metric. Operators only — gated
	// by minimum_plan = 'scale' in migrations/20260905000000001.
	"canary_stuck_step",
	"safedeploy_audit_emit_failing",
	"deployment_audit_gc_failing",
	"canary_fleet_in_flight_high",
	"mcp_tasks_oldest_age_seconds",
	"mcp_tasks_metrics_stale",
	"mcp_task_promotion_hold_age_seconds",
	"mcp_policy_unconverged_gateways",
	"mcp_policy_unverified",
	MetricMCPReadinessUnhealthy, MetricMCPCatalogDrift, MetricMCPCatalogMonitorUnavailable,
	MetricMCPOAuthReauthorization, MetricMCPOAuthRenewalFailed, MetricMCPOAuthRetirementExpiring, MetricMCPOAuthIssuanceUnknown,
	// ADR-745: one pushed custom metric, named by custom_metric_name.
	AlertRuleMetricCustomMetric,
	// ADR-20261018083536: log events matching the rule's log_query.
	AlertRuleMetricLogSearchMatches,
}

// AlertRuleMetricCustomMetric is the metric whose rules name one pushed
// custom metric (ADR-745). The rule is app-scoped and webhook-only.
const AlertRuleMetricCustomMetric = "custom_metric"

// CustomMetricAlertWindowSpecs are the windows a custom_metric rule may use:
// longer windows average a pushed gauge over days, which hides the incident
// the alert exists to catch. Mirrors alert_rules_custom_metric_chk.
var CustomMetricAlertWindowSpecs = []string{"5m", "15m", "1h", "6h", "24h"}

// AlertRuleMetricLogSearchMatches counts an app's log events matching the
// rule's log_query (a canonical log search filter string) within the window
// (ADR-20261018083536). Like custom_metric it is app-scoped and webhook-only.
const AlertRuleMetricLogSearchMatches = "log_search_matches"

// LogSearchAlertWindowSpecs are the windows a log_search_matches rule may
// use; a text filter covers at most a day. Mirrors alert_rules_log_search_chk.
var LogSearchAlertWindowSpecs = []string{"5m", "15m", "1h", "6h", "24h"}

// ADR-747 SLO alert metrics. Both are app-scoped and name one SLO by slo_id.
// slo_budget_burn is the multi-window burn rate against the SLO's own
// objective; slo_budget_remaining_pct is the share of its budget left.
const (
	AlertRuleMetricSLOBudgetBurn      = "slo_budget_burn"
	AlertRuleMetricSLOBudgetRemaining = "slo_budget_remaining_pct"
)

// IsSLOAlertMetric reports whether a metric names a customer SLO via slo_id.
func IsSLOAlertMetric(metric string) bool {
	return metric == AlertRuleMetricSLOBudgetBurn || metric == AlertRuleMetricSLOBudgetRemaining
}

// ADR-748 synthetic check alert metrics. Both are app-scoped and name one
// check by synthetic_check_id: the count of failed runs since the last
// success, and the p95 latency of successful runs in the rule window.
const (
	AlertRuleMetricSyntheticConsecutiveFailures = "synthetic_check_consecutive_failures"
	AlertRuleMetricSyntheticLatencyP95          = "synthetic_check_latency_p95_ms"
)

// IsSyntheticCheckAlertMetric reports whether a metric names a check via synthetic_check_id.
func IsSyntheticCheckAlertMetric(metric string) bool {
	return metric == AlertRuleMetricSyntheticConsecutiveFailures || metric == AlertRuleMetricSyntheticLatencyP95
}

// alertMetricCapabilities names the product capability an alert metric needs
// beyond alerts' own (ADR-20261023115741).
var alertMetricCapabilities = map[string]string{
	AlertRuleMetricCustomMetric:                 "custom-metric-history",
	AlertRuleMetricLogSearchMatches:             "log-search",
	AlertRuleMetricSLOBudgetBurn:                "custom-slos",
	AlertRuleMetricSLOBudgetRemaining:           "custom-slos",
	AlertRuleMetricSyntheticConsecutiveFailures: "synthetic-checks",
	AlertRuleMetricSyntheticLatencyP95:          "synthetic-checks",
	AlertMetricRouteInsightsDetected:            "route-insights",
	AlertMetricRouteMonitorIncidents:            "production-route-monitoring",
	AlertMetricRouteHealthHolds:                 "route-health-canary-guard",
	AlertMetricAIBudgetAlerts:                   "ai-gateway",
	AlertMetricAgentRunFailures:                 "agents",
	AlertMetricAgentMissedRuns:                  "agents",
	AlertMetricAgentRunLoops:                    "agents",
	AlertMetricAgentRunSpend:                    "agents",
	AlertMetricAgentRunScore:                    "agents",
}

// AlertMetricCapability returns the capability an alert metric needs beyond
// alerts', if any. apid refuses creating such a rule while the capability is
// off for the account, and meterd stops evaluating it (ADR-20261028101615).
func AlertMetricCapability(metric string) (string, bool) {
	capability, ok := alertMetricCapabilities[metric]
	return capability, ok
}

// AllowedAlertRuleComparisons is the closed set for the `comparison` field.
var AllowedAlertRuleComparisons = []string{"gt", "gte", "lt", "lte"}

// Baseline comparisons (ADR-744): threshold is a multiplier of the app's
// usual value rather than an absolute number.
const (
	AlertComparisonAboveBaseline = "above_baseline"
	AlertComparisonBelowBaseline = "below_baseline"
)

// IsAnomalyAlertComparison reports whether comparison is a baseline one.
func IsAnomalyAlertComparison(comparison string) bool {
	return comparison == AlertComparisonAboveBaseline || comparison == AlertComparisonBelowBaseline
}

// ValidateAnomalyAlertRule checks a baseline rule's metric, multiplier, and
// scope. It returns "" when valid, otherwise a customer-facing reason.
func ValidateAnomalyAlertRule(metric, comparison string, multiplier float64, appScoped bool) string {
	if _, ok := AnomalyAlertMetrics[metric]; !ok {
		return "baseline comparisons support error_rate_pct, latency_p95_ms, latency_p99_ms, cold_start_pct, and request_count"
	}
	if !appScoped {
		return "baseline comparisons require an app-scoped rule"
	}
	switch comparison {
	case AlertComparisonAboveBaseline:
		if multiplier < AnomalyAboveMultiplierMin || multiplier > AnomalyAboveMultiplierMax {
			return fmt.Sprintf("above_baseline threshold is a multiplier between %.1f and %.0f", AnomalyAboveMultiplierMin, AnomalyAboveMultiplierMax)
		}
	case AlertComparisonBelowBaseline:
		if metric != "request_count" {
			return "below_baseline is supported for request_count only"
		}
		if multiplier < AnomalyBelowMultiplierMin || multiplier > AnomalyBelowMultiplierMax {
			return fmt.Sprintf("below_baseline threshold is a fraction between %.2f and %.2f", AnomalyBelowMultiplierMin, AnomalyBelowMultiplierMax)
		}
	}
	return ""
}

// AllowedAlertRuleWindowSpecs is the closed set for the `window_spec` field.
// Bounded by Prometheus retention (15d).
var AllowedAlertRuleWindowSpecs = []string{
	"5m", "15m", "1h", "6h", "24h", "7d", "15d",
}

// AllowedAlertRuleFailureSources is the closed set for the optional
// `failure_source` field. Only populated when metric == failed_invocations;
// otherwise the DB's alert_rules_failure_source_xor_chk constraint rejects
// the row.
var AllowedAlertRuleFailureSources = []string{
	"any", "cron", "queue", "delayed_task", "async_invoke", "inbound_webhook",
}

// AllowedAlertRuleStates is the closed set for the read-only `state`
// field on the response.
var AllowedAlertRuleStates = []string{"ok", "firing", "degraded", "unknown"}

// AllowedAlertRuleActions is the closed set for the `action` field on
// alert_rules. Mirrors the alert_rules_action_chk DB constraint
// (migrations/00481_alert_rules_action.sql). When set to anything
// other than "webhook", the alert evaluator fans out to the new
// pkg/alerts.ActionExecutor seam in addition to the legacy Dispatcher
// webhook fan-out. Issue #976 / ADR-122 / SAFE-RELEASES-B.
var AllowedAlertRuleActions = []string{"webhook", "rollback", "demote", "promote"}

// AllowedAlertRuleAction returns true iff v is in
// AllowedAlertRuleActions. Mirrors the membership-helper pattern at
// AllowedAlertRuleMetric / AllowedAlertRuleComparison / etc.
func AllowedAlertRuleAction(v string) bool {
	return containsString(AllowedAlertRuleActions, v)
}

// IsEdgeSecurityAlertMetric reports metrics that external traffic can drive
// (pre-auth decisions and edge validation). Alerts on them must never change a
// deployment, or an attacker could trigger a rollback.
func IsEdgeSecurityAlertMetric(metric string) bool {
	switch metric {
	case "pre_auth_target_threshold", "pre_auth_target_signal_gap_pct", "pre_auth_pressure", "edge_validation_failures", "edge_rejections", "edge_waf_detections":
		return true
	}
	return false
}

// Pre-auth target observations, signal health, and MCP task signals are
// notification-only; their alerts must never change a deployment.
func AlertRuleActionAllowedForMetric(metric, action string) bool {
	if IsEventRetentionAlertMetric(metric) || IsEventRecoveryAlertMetric(metric) || IsEventConsumerAlertMetric(metric) || IsEdgeSecurityAlertMetric(metric) ||
		metric == "workflow_failures" || metric == "workflow_schedule_quota_skips" ||
		metric == "workflow_pending_age_seconds" || metric == "workflow_waiting_age_seconds" || metric == "workflow_due_age_seconds" ||
		metric == AlertRuleMetricCustomMetric || metric == AlertRuleMetricLogSearchMatches || metric == "queue_backlog" || metric == "queue_oldest_age_seconds" || IsEdgeRuleAlertMetric(metric) || metric == AlertMetricRouteInsightsDetected || IsRouteAlertMetric(metric) ||
		metric == AlertMetricAIBudgetAlerts || metric == AlertMetricJobFailures || metric == AlertMetricSandboxRefusedConnections || metric == AlertMetricCronMissedRuns || IsAgentAlertMetric(metric) || IsCacheAlertMetric(metric) {
		return action == "" || action == "webhook"
	}
	if metric == AlertMetricBootFailures {
		// Rollback only undoes a completed release inside its post-deploy
		// window, on that release's own boots (ADR-605 amendment 2); an
		// app-wide count never acts on an in-flight canary.
		return action == "" || action == "webhook" || action == "rollback"
	}
	if metric == MetricMCPReadinessUnhealthy || IsMCPProtocolMetric(metric) || IsMCPConnectionHealthMetric(metric) || IsMCPCatalogMonitorMetric(metric) || IsMCPPolicyConvergenceMetric(metric) || metric == "mcp_tasks_oldest_age_seconds" || metric == "mcp_tasks_metrics_stale" || metric == "mcp_task_promotion_hold_age_seconds" {
		return action == "" || action == "webhook"
	}
	return true
}

// CreateAlertRuleRequest is the POST /v1/apps/{slug}/alerts body.
// AppID is the URL slug, not the body — same shape as the per-app
// custom-domain and metric routes.
type CreateAlertRuleRequest struct {
	MCPReadinessScope               string  `json:"mcp_readiness_scope,omitempty"`
	MCPMinCalls                     *int    `json:"mcp_min_calls,omitempty"`
	MCPForMinutes                   *int    `json:"mcp_for_minutes,omitempty"`
	EventSubscriptionID             string  `json:"event_subscription_id,omitempty"`
	EdgeRuleID                      string  `json:"edge_rule_id,omitempty"` // ADR-1192
	PostDeployRollbackWindowSeconds *int    `json:"post_deploy_rollback_window_seconds,omitempty"`
	Name                            string  `json:"name"`
	Enabled                         *bool   `json:"enabled,omitempty"`
	ObserveOnly                     bool    `json:"observe_only,omitempty"`
	EnvironmentScope                string  `json:"environment_scope,omitempty"`
	Metric                          string  `json:"metric"`
	Comparison                      string  `json:"comparison"`
	Threshold                       float64 `json:"threshold"`
	WindowSpec                      string  `json:"window_spec"`
	FailureSource                   string  `json:"failure_source,omitempty"`
	CustomMetricName                string  `json:"custom_metric_name,omitempty"`
	// CustomMetricLabels selects the one labelled series of the custom
	// metric with exactly these labels (ADR-20261108160000 slice C2);
	// without it the rule reads the metric's aggregate.
	CustomMetricLabels map[string]string `json:"custom_metric_labels,omitempty"`
	LogQuery           string            `json:"log_query,omitempty"`
	SLOID              string            `json:"slo_id,omitempty"`
	SyntheticCheckID   string            `json:"synthetic_check_id,omitempty"`
	// JobName narrows a job_failures rule to the account's job of that
	// name; CronID narrows a failed_invocations rule with failure_source
	// cron to one cron of the app (ADR-045 amendment 1).
	JobName string `json:"job_name,omitempty"`
	CronID  string `json:"cron_id,omitempty"`
	// AgentName narrows an agent metric's rule (IsAgentAlertMetric) to
	// one hosted agent (ADR-20261225110748).
	AgentName string `json:"agent_name,omitempty"`
	// AgentScoreName narrows an agent_run_score_avg rule to one score.
	AgentScoreName string `json:"agent_score_name,omitempty"`
	// ChannelIDs are ADR-749 notification channels the rule delivers to.
	// With at least one channel, webhook_url and webhook_secret may be omitted.
	ChannelIDs                 []string `json:"channel_ids,omitempty"`
	Action                     *string  `json:"action,omitempty"`
	WebhookURL                 string   `json:"webhook_url"`
	WebhookSecret              string   `json:"webhook_secret"`
	CooldownMinutes            *int     `json:"cooldown_minutes,omitempty"`
	RecoveryConfirmationChecks *int     `json:"recovery_confirmation_checks,omitempty"`
	// NotifyResolved also sends the webhook a signed resolve event when the
	// rule recovers (ADR-20261029203000). Needs webhook_url.
	NotifyResolved bool `json:"notify_resolved,omitempty"`
}

// UpdateAlertRuleRequest is the PATCH body. Every editable field is
// pointer-typed so the handler can distinguish "omitted" (leave
// alone) from "zero" (clear). Mirrors UpdateCronRequest and
// state.UpdateAlertRuleParams.
//
// FailureSource is intentionally NOT here: the
// alert_rules_failure_source_xor_chk constraint forbids rotating the
// metric family in isolation (see pkg/state/types.go:511-518), and
// UpdateAlertRuleParams intentionally omits the field. PR 3's
// handler rejects metric-family swaps with 400
// ErrAlertRuleInvalid("metric family cannot change; delete and recreate").
type UpdateAlertRuleRequest struct {
	MCPReadinessScope               *string  `json:"mcp_readiness_scope,omitempty"`
	MCPMinCalls                     *int     `json:"mcp_min_calls,omitempty"`
	MCPForMinutes                   *int     `json:"mcp_for_minutes,omitempty"`
	PostDeployRollbackWindowSeconds *int     `json:"post_deploy_rollback_window_seconds,omitempty"`
	Name                            *string  `json:"name,omitempty"`
	Enabled                         *bool    `json:"enabled,omitempty"`
	ObserveOnly                     *bool    `json:"observe_only,omitempty"`
	EnvironmentScope                *string  `json:"environment_scope,omitempty"`
	Metric                          *string  `json:"metric,omitempty"`
	Comparison                      *string  `json:"comparison,omitempty"`
	Threshold                       *float64 `json:"threshold,omitempty"`
	WindowSpec                      *string  `json:"window_spec,omitempty"`
	// ChannelIDs replaces the rule's notification channels; an empty list
	// clears them (allowed only while the rule has a webhook).
	ChannelIDs                 *[]string `json:"channel_ids,omitempty"`
	Action                     *string   `json:"action,omitempty"`
	WebhookURL                 *string   `json:"webhook_url,omitempty"`
	WebhookSecret              *string   `json:"webhook_secret,omitempty"`
	CooldownMinutes            *int      `json:"cooldown_minutes,omitempty"`
	RecoveryConfirmationChecks *int      `json:"recovery_confirmation_checks,omitempty"`
	NotifyResolved             *bool     `json:"notify_resolved,omitempty"`
	// JobName, CronID and AgentName change a failure rule's filter (ADR-045
	// amendment 1); omitted keeps it, "" clears it.
	JobName   *string `json:"job_name,omitempty"`
	CronID    *string `json:"cron_id,omitempty"`
	AgentName *string `json:"agent_name,omitempty"`
	// AgentScoreName changes an agent_run_score_avg rule's score likewise.
	AgentScoreName *string `json:"agent_score_name,omitempty"`
}

// RotateAlertRuleSecretRequest carries a caller-supplied replacement. The
// receiver can install this value before the request, then atomically switch
// Gregale to it. The write response and all later reads remain masked.
type RotateAlertRuleSecretRequest struct {
	WebhookSecret string `json:"webhook_secret"`
}

// AlertRuleResponse is the GET / list / create / update shape. It
// mirrors state.AlertRule but drops the sealed ciphertext and renders
// the masked constant in webhook_secret_sealed_masked. Times are
// RFC3339 strings (precedent: CronResponse, InstanceResponse).
//
// The closed-set vocabularies (metric / comparison / window_spec /
// failure_source / state) are plain strings — see AllowedAlertRule*
// for membership. The handler maps them from the corresponding
// state.* typed values at the boundary (handles the import cycle
// for us).
type AlertRuleResponse struct {
	AnomalyEvaluation   *AlertAnomalyEvaluation   `json:"anomaly_evaluation,omitempty"`
	ObservedIncidents   []AlertObservedIncident   `json:"observed_incidents,omitempty"`
	ObservationCoverage *AlertObservationCoverage `json:"observation_coverage,omitempty"`

	MCPReadinessScope               string `json:"mcp_readiness_scope,omitempty"`
	MCPMinCalls                     int    `json:"mcp_min_calls,omitempty"`
	MCPForMinutes                   int    `json:"mcp_for_minutes,omitempty"`
	EventSubscriptionID             string `json:"event_subscription_id,omitempty"`
	EdgeRuleID                      string `json:"edge_rule_id,omitempty"`
	PostDeployRollbackWindowSeconds int    `json:"post_deploy_rollback_window_seconds,omitempty"`
	ID                              string `json:"id"`
	AppID                           string `json:"app_id"`
	// EnvironmentID is the stage the rule belongs to; omitted for
	// production.
	EnvironmentID              string            `json:"environment_id,omitempty"`
	Name                       string            `json:"name"`
	Enabled                    bool              `json:"enabled"`
	ObserveOnly                bool              `json:"observe_only,omitempty"`
	EnvironmentScope           string            `json:"environment_scope,omitempty"`
	Metric                     string            `json:"metric"`
	Comparison                 string            `json:"comparison"`
	Threshold                  float64           `json:"threshold"`
	WindowSpec                 string            `json:"window_spec"`
	FailureSource              string            `json:"failure_source,omitempty"`
	CustomMetricName           string            `json:"custom_metric_name,omitempty"`
	CustomMetricLabels         map[string]string `json:"custom_metric_labels,omitempty"`
	LogQuery                   string            `json:"log_query,omitempty"`
	SLOID                      string            `json:"slo_id,omitempty"`
	SyntheticCheckID           string            `json:"synthetic_check_id,omitempty"`
	JobName                    string            `json:"job_name,omitempty"`
	CronID                     string            `json:"cron_id,omitempty"`
	AgentName                  string            `json:"agent_name,omitempty"`
	AgentScoreName             string            `json:"agent_score_name,omitempty"`
	ChannelIDs                 []string          `json:"channel_ids,omitempty"`
	Action                     string            `json:"action"`
	WebhookURL                 string            `json:"webhook_url"`
	WebhookSecretSealedMasked  string            `json:"webhook_secret_sealed_masked"`
	NotifyResolved             bool              `json:"notify_resolved,omitempty"`
	CooldownMinutes            int               `json:"cooldown_minutes"`
	RecoveryConfirmationChecks int               `json:"recovery_confirmation_checks,omitempty"`
	State                      string            `json:"state"`
	LastFiredAt                string            `json:"last_fired_at,omitempty"`
	LastEvaluatedAt            string            `json:"last_evaluated_at,omitempty"`
	CreatedAt                  string            `json:"created_at"`
	UpdatedAt                  string            `json:"updated_at"`
}

// AlertRuleRow is the closed-set-typed counterpart of AlertRuleResponse,
// mirroring state.AlertRule verbatim. Used by the handler at the
// pkg/api ↔ pkg/state boundary so the conversion from typed to string
// stays in one place. NOT exported on the wire — kept here so the
// handler test can pin the mapping without dragging pkg/state into
// pkg/api_test.
type AlertRuleRow struct {
	MCPReadinessScope               string
	MCPMinCalls                     int
	MCPForMinutes                   int
	EventSubscriptionID             string
	EdgeRuleID                      string
	PostDeployRollbackWindowSeconds int
	ID                              string
	AppID                           string
	Name                            string
	Enabled                         bool
	ObserveOnly                     bool
	EnvironmentScope                string
	Metric                          string
	Comparison                      string
	Threshold                       float64
	WindowSpec                      string
	FailureSource                   string
	CustomMetricName                string
	CustomMetricLabels              map[string]string
	LogQuery                        string
	SLOID                           string
	SyntheticCheckID                string
	JobName, CronID, AgentName      string
	AgentScoreName                  string
	Action                          string
	WebhookURL                      string
	NotifyResolved                  bool
	CooldownMinutes                 int
	RecoveryConfirmationChecks      int
	State                           string
	LastFiredAt                     time.Time
	LastEvaluatedAt                 time.Time
	CreatedAt                       time.Time
	UpdatedAt                       time.Time
}

// AlertRuleResponseFromRow maps a wire-shaped row (closed sets as
// strings) to the response DTO. Drops the sealed secret; renders the
// masked constant. Times are RFC3339 strings; zero times serialise as
// empty so the omitempty tag drops them.
//
// This is the load-bearing shape at the pkg/api ↔ pkg/state boundary:
// pkg/api/alerts.go defines the DTO and the converter; pkg/state
// defines the typed row. The handler in cmd/apid does the conversion
// at the seam so neither side imports the other (precedent: PR #327).
func AlertRuleResponseFromRow(r AlertRuleRow) AlertRuleResponse {
	return AlertRuleResponse{
		MCPReadinessScope: r.MCPReadinessScope, MCPMinCalls: r.MCPMinCalls, MCPForMinutes: r.MCPForMinutes,
		EventSubscriptionID:             r.EventSubscriptionID,
		EdgeRuleID:                      r.EdgeRuleID,
		PostDeployRollbackWindowSeconds: r.PostDeployRollbackWindowSeconds,
		ID:                              r.ID,
		AppID:                           r.AppID,
		Name:                            r.Name,
		Enabled:                         r.Enabled,
		ObserveOnly:                     r.ObserveOnly,
		EnvironmentScope:                r.EnvironmentScope,
		Metric:                          r.Metric,
		Comparison:                      r.Comparison,
		Threshold:                       r.Threshold,
		WindowSpec:                      r.WindowSpec,
		FailureSource:                   r.FailureSource,
		CustomMetricName:                r.CustomMetricName,
		CustomMetricLabels:              r.CustomMetricLabels,
		LogQuery:                        r.LogQuery,
		SLOID:                           r.SLOID,
		SyntheticCheckID:                r.SyntheticCheckID,
		JobName:                         r.JobName,
		CronID:                          r.CronID,
		AgentName:                       r.AgentName,
		AgentScoreName:                  r.AgentScoreName,
		Action:                          r.Action,
		WebhookURL:                      r.WebhookURL,
		WebhookSecretSealedMasked:       AlertRuleWebhookSecretMasked,
		NotifyResolved:                  r.NotifyResolved,
		CooldownMinutes:                 r.CooldownMinutes,
		RecoveryConfirmationChecks:      r.RecoveryConfirmationChecks,
		State:                           r.State,
		LastFiredAt:                     FormatAlertTime(r.LastFiredAt),
		LastEvaluatedAt:                 FormatAlertTime(r.LastEvaluatedAt),
		CreatedAt:                       FormatAlertTime(r.CreatedAt),
		UpdatedAt:                       FormatAlertTime(r.UpdatedAt),
	}
}

// RotateAlertRuleSecretResponse is the rotate-secret response. The
// plaintext is server-minted and NEVER returned to the customer; the
// only signal is the rotated-at timestamp + the masked constant.
type RotateAlertRuleSecretResponse struct {
	RotatedAt                 string `json:"rotated_at"`
	WebhookSecretSealedMasked string `json:"webhook_secret_sealed_masked"`
}

// FormatAlertTime serialises t as an RFC3339 string. Zero times
// serialise as empty so the JSON omits them via the omitempty tag
// (last_fired_at, last_evaluated_at). CreatedAt / UpdatedAt carry
// the empty string on the wire too — never "0001-01-01T00:00:00Z".
//
// Exported so the test in pkg/api/alerts_test.go can pin the zero-time
// and timezone-normalisation invariants at the package boundary.
func FormatAlertTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// IsFiniteFloat returns true iff v is finite (not NaN, not ±Inf).
// PR 3's body validator rejects non-finite thresholds before they
// reach the DB — Postgres NUMERIC accepts NaN via float8 paths but
// the Go sql layer coerces to NULL silently, which would surface as
// a stale 0.0 alert row. Defence in depth at the API boundary.
func IsFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// containsString returns true iff needle is in haystack. Used by the
// closed-set validators in the handler. Kept here so pkg/api owns the
// membership check (not pkg/state, not cmd/apid) — the closed sets
// live here too.
func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// AllowedAlertRuleMetric / AllowedAlertRuleComparison /
// AllowedAlertRuleWindowSpec / AllowedAlertRuleFailureSource /
// AllowedAlertRuleState are the membership predicates the handler
// uses. Each delegates to containsString over the matching slice so
// the closed-set list and the predicate stay co-located.
func AllowedAlertRuleMetric(v string) bool { return containsString(AllowedAlertRuleMetrics, v) }
func AllowedAlertRuleComparison(v string) bool {
	return containsString(AllowedAlertRuleComparisons, v)
}
func AllowedAlertRuleWindowSpec(v string) bool {
	return containsString(AllowedAlertRuleWindowSpecs, v)
}
func AllowedAlertRuleFailureSource(v string) bool {
	return containsString(AllowedAlertRuleFailureSources, v)
}
func AllowedAlertRuleState(v string) bool { return containsString(AllowedAlertRuleStates, v) }

// TrimNonEmpty trims surrounding whitespace from s and returns the
// trimmed string along with whether the result is non-empty. Used by
// the validator for the rule name + URL fields so a payload like
// `{"name":"  "}` is rejected with the same 400 a missing name would
// get — no silent trim-and-accept.
func TrimNonEmpty(s string) (string, bool) {
	t := strings.TrimSpace(s)
	return t, t != ""
}

// Edge-rule activity metrics (ADR-1192).
const (
	AlertMetricEdgeRuleHits    = "edge_rule_hits"
	AlertMetricEdgeRuleLogHits = "edge_rule_log_hits"
	// AlertMetricEdgeRuleActivity counts a rule's matches in either mode
	// (enforced + log-mode), so an alert keeps working when the rule is
	// switched from log mode to enforce (ADR-1192 amendment).
	AlertMetricEdgeRuleActivity  = "edge_rule_activity"
	AlertMetricCacheRefreshWakes = "cache_refresh_wakes"
)

// AlertMetricRouteInsightsDetected counts an app's route insights that
// became active within the rule's window (ADR-20261020161310).
const AlertMetricRouteInsightsDetected = "route_insights_detected"

// RouteInsightAlertWindowSpecs are the windows route insight alerts accept:
// insights are evaluated every six hours, so a shorter window can miss one.
var RouteInsightAlertWindowSpecs = []string{"6h", "24h", "7d"}

// RouteInsightAlertNotes caps how many insight messages one notification
// carries.
const RouteInsightAlertNotes = 5

// ValidateRouteInsightAlert checks a route_insights_detected rule: an app
// scope and a window the six-hourly evaluation can answer. Mirrors the
// alert_rules_route_insights_chk constraint.
func ValidateRouteInsightAlert(metric, windowSpec, appID string) *Problem {
	if metric != AlertMetricRouteInsightsDetected {
		return nil
	}
	if appID == "" {
		return ErrAlertRuleInvalid("route insight alerts require an app")
	}
	if !containsString(RouteInsightAlertWindowSpecs, windowSpec) {
		return ErrAlertRuleInvalid("route insight alerts use window_spec " + strings.Join(RouteInsightAlertWindowSpecs, ", ") + " (insights are evaluated every 6h)")
	}
	return nil
}

// Route alert metrics (ADR-20261028110044): production route monitor
// incidents and canaries held by the route health guard reach alert rules and
// notification channels, not only app webhooks.
const (
	// AlertMetricRouteMonitorIncidents counts the app's route monitor
	// incidents open at any time within the window.
	AlertMetricRouteMonitorIncidents = "route_monitor_incidents"
	// AlertMetricRouteHealthHolds counts the app's canaries the enforce-mode
	// route health guard holds now, plus those it aborted within the window.
	AlertMetricRouteHealthHolds = "route_health_holds"
)

// RouteAlertWindowSpecs are the windows route alerts accept: monitors are
// evaluated every minute and canaries checked on every step.
var RouteAlertWindowSpecs = []string{"5m", "15m", "1h", "6h", "24h"}

// RouteAlertNotes caps how many incidents or holds one notification lists.
const RouteAlertNotes = 5

// IsRouteAlertMetric reports whether metric is a route alert metric.
func IsRouteAlertMetric(metric string) bool {
	return metric == AlertMetricRouteMonitorIncidents || metric == AlertMetricRouteHealthHolds
}

// ValidateRouteAlert checks a route alert rule: an app scope and a route alert
// window. Mirrors the alert_rules_route_alerts_chk constraint. AI budget
// alerts share the same scope and windows and are checked here too.
func ValidateRouteAlert(metric, windowSpec, appID string) *Problem {
	if (metric == AlertMetricOOMKills || metric == AlertMetricBootFailures) && appID == "" {
		return ErrAlertRuleInvalid(metric + " alerts require an app")
	}
	if metric == AlertMetricAIBudgetAlerts {
		return ValidateAIBudgetAlert(metric, windowSpec, appID)
	}
	if metric == AlertMetricNegativeMarginCustomers {
		return ValidateNegativeMarginAlert(windowSpec)
	}
	if !IsRouteAlertMetric(metric) && !IsCacheAlertMetric(metric) {
		return nil
	}
	if appID == "" {
		return ErrAlertRuleInvalid(metric + " alerts require an app")
	}
	if !containsString(RouteAlertWindowSpecs, windowSpec) {
		return ErrAlertRuleInvalid(metric + " alerts use window_spec " + strings.Join(RouteAlertWindowSpecs, ", "))
	}
	return nil
}

// AlertMetricAIBudgetAlerts counts the AI budget threshold crossings (80%
// and 100% of a daily or monthly budget) of the integrations bound to the
// app within the window, leaving out other apps' own budgets, so channels
// carry what the outbound.ai_budget.threshold webhook carried alone before
// (ADR 20261027132936 amendment 2).
const AlertMetricAIBudgetAlerts = "ai_budget_alerts"

// AlertMetricOOMKills counts the app's instances killed for running out of
// memory within the window: the kills `gregale debug status` lists. A crash
// loop on a too-small plan was visible only there, with no alert a customer
// could set (Observe audit 2026-11-21, finding 18). App-scoped.
const AlertMetricOOMKills = "oom_kills"

// AlertMetricBootFailures counts the app's failed VM boots within the window,
// leaving out mirror-mode boots of a candidate deployment and schedd's own
// runtime-state write failures. An app that crashes on start and scales to
// zero between wakes answers some requests and never trips api_up; support
// saw these as boot_failing attention signals with no alert a customer could
// set. App-scoped. Rollback needs a post-deploy rollback window and undoes
// only a completed release, on that release's own evidence: its failed boots
// on otherwise healthy nodes meet the rule and it has not started once since
// cutover, so a node or fleet fault under a healthy release never rolls it
// back. It never acts on an in-flight canary (ADR-605 amendment 2).
const AlertMetricBootFailures = "boot_failures"

// AlertMetricJobFailures counts the account's job runs that finished failed
// or dead-lettered within the window. Jobs belong to the account, so a rule
// on any app counts every job, like account_spend_eur. Webhook action only:
// a failing job is no reason to roll back an app.
const AlertMetricJobFailures = "job_failures"

// Managed cache alerts (ADR-20261116192126 amendment 2) read the usage
// samples gatewayd-internal takes on client connections, at most once a
// minute. A cache nobody uses has no samples and never fires. Set on the
// cache's app (the cache name); webhook action only.
const (
	// AlertMetricCacheMemoryUsedPct is the highest used memory, as a
	// percentage of maxmemory, sampled within the window.
	AlertMetricCacheMemoryUsedPct = "cache_memory_used_pct"
	// AlertMetricCacheEvictedKeys counts the keys the cache evicted within
	// the window to stay under maxmemory.
	AlertMetricCacheEvictedKeys = "cache_evicted_keys"
	// AlertMetricCacheResets counts the times the cache came back empty
	// within the window without a resize or update: its VM restarted
	// rather than resuming from a snapshot.
	AlertMetricCacheResets = "cache_resets"
)

// IsCacheAlertMetric reports whether metric is a managed cache alert metric.
func IsCacheAlertMetric(metric string) bool {
	return metric == AlertMetricCacheMemoryUsedPct || metric == AlertMetricCacheEvictedKeys || metric == AlertMetricCacheResets
}

// AIBudgetAlertNotes caps how many crossings one notification lists.
const AIBudgetAlertNotes = 5

// AlertMetricNegativeMarginCustomers counts the account's customers whose
// month-to-date USD margin is below zero, from apid's hourly margin check
// (ADR-20261209093623 amendment 1). Customers belong to the account, so a
// rule on any app counts them all, like job_failures. Webhook action only.
const AlertMetricNegativeMarginCustomers = "negative_margin_customers"

// NegativeMarginAlertWindowSpecs are the windows a negative margin rule
// accepts: the check runs hourly, so a shorter window says nothing more.
var NegativeMarginAlertWindowSpecs = []string{"1h", "6h", "24h"}

// ValidateNegativeMarginAlert checks a negative_margin_customers rule's
// window. Mirrors alert_rules_negative_margin_customers_chk.
func ValidateNegativeMarginAlert(windowSpec string) *Problem {
	if !containsString(NegativeMarginAlertWindowSpecs, windowSpec) {
		return ErrAlertRuleInvalid(AlertMetricNegativeMarginCustomers + " alerts use window_spec " + strings.Join(NegativeMarginAlertWindowSpecs, ", "))
	}
	return nil
}

// AlertMetricSandboxRefusedConnections counts the connections the account's
// sandbox sessions tried within the window and were not allowed to make
// (ADR-20270101090000 §5), from the sandbox traffic log. Sessions belong to
// the account, so a rule on any app counts them all, like job_failures.
// Webhook action only.
const AlertMetricSandboxRefusedConnections = "sandbox_refused_connections"

// ValidateSandboxRefusalAlert checks a sandbox_refused_connections rule: a
// count above a threshold, over a window no longer than the
// shortest traffic log, a day. Mirrors alert_rules_sandbox_refusals_chk.
func ValidateSandboxRefusalAlert(metric, comparison, windowSpec string, threshold float64) *Problem {
	if metric != AlertMetricSandboxRefusedConnections {
		return nil
	}
	switch {
	case !containsString(RouteAlertWindowSpecs, windowSpec):
		return ErrAlertRuleInvalid(metric + " alerts use window_spec " + strings.Join(RouteAlertWindowSpecs, ", "))
	case comparison != "gt" && comparison != "gte":
		return ErrAlertRuleInvalid(metric + " alerts use comparison gt or gte")
	case threshold < 0:
		return ErrAlertRuleInvalid(metric + " threshold is a number of connections, 0 or more")
	}
	return nil
}

// ValidateAIBudgetAlert checks an ai_budget_alerts rule: an app scope and a
// route alert window. Mirrors the alert_rules_ai_budget_alerts_chk
// constraint.
func ValidateAIBudgetAlert(metric, windowSpec, appID string) *Problem {
	if metric != AlertMetricAIBudgetAlerts {
		return nil
	}
	if appID == "" {
		return ErrAlertRuleInvalid(metric + " alerts require an app")
	}
	if !containsString(RouteAlertWindowSpecs, windowSpec) {
		return ErrAlertRuleInvalid(metric + " alerts use window_spec " + strings.Join(RouteAlertWindowSpecs, ", "))
	}
	return nil
}

// EdgeRuleAlertWindowSpecs are the windows edge-rule activity alerts
// accept: hit counts are kept in hourly buckets for 14 days (ADR-960), so
// sub-hour windows cannot be answered and 15d outlives retention.
var EdgeRuleAlertWindowSpecs = []string{"1h", "6h", "24h", "7d"}

// IsEdgeRuleAlertMetric reports whether metric uses an edge-rule selector
// (ADR-1192).
func IsEdgeRuleAlertMetric(metric string) bool {
	return metric == AlertMetricEdgeRuleHits || metric == AlertMetricEdgeRuleLogHits || metric == AlertMetricEdgeRuleActivity || metric == AlertMetricCacheRefreshWakes
}

func IsEventConsumerAlertMetric(metric string) bool {
	if IsEventConsumerExecutionAlertMetric(metric) {
		return true
	}
	switch metric {
	case "event_pending_recipients", "event_oldest_pending_seconds", "event_retry_rate_per_second", "event_terminal_failure_pct", "event_routing_latency_p95_seconds", "event_paused_seconds", "event_drain_rate_per_second":
		return true
	}
	return false
}

// AlertMetricActionRestriction explains why an observation-only metric cannot
// run a deployment action.
func AlertMetricActionRestriction(metric string) string {
	if metric == MetricMCPReadinessUnhealthy {
		return "MCP readiness alerts support webhook action only"
	}
	if IsMCPProtocolMetric(metric) {
		return "MCP performance alerts support webhook action only"
	}
	if IsMCPConnectionHealthMetric(metric) {
		return "MCP connection health alerts support webhook action only"
	}
	if IsMCPCatalogMonitorMetric(metric) {
		return "MCP catalog monitoring alerts support webhook action only"
	}
	if IsMCPPolicyConvergenceMetric(metric) {
		return "MCP policy convergence alerts support webhook action only"
	}
	switch metric {
	case "mcp_task_promotion_hold_age_seconds":
		return "MCP promotion hold alerts support webhook action only"
	case "mcp_tasks_oldest_age_seconds":
		return "MCP task age alerts support webhook action only"
	case "mcp_tasks_metrics_stale":
		return "MCP task metrics freshness alerts support webhook action only"
	case AlertRuleMetricLogSearchMatches:
		return "log search alerts support webhook action only"
	case AlertMetricAIBudgetAlerts:
		return "AI budget alerts support webhook action only"
	case AlertMetricBootFailures:
		return "boot failure alerts support webhook and rollback actions; rollback needs post_deploy_rollback_window_seconds"
	case AlertMetricJobFailures:
		return "job failure alerts support webhook action only"
	case AlertMetricSandboxRefusedConnections:
		return "sandbox refusal alerts support webhook action only"
	case AlertMetricCronMissedRuns:
		return "missed cron run alerts support webhook action only"
	case AlertMetricAgentRunFailures, AlertMetricAgentMissedRuns, AlertMetricAgentRunLoops, AlertMetricAgentRunSpend, AlertMetricAgentRunScore:
		return "agent alerts support webhook action only"
	}
	return "pre-auth target metrics support webhook action only"
}

// AlertMetricCronMissedRuns counts a production cron's scheduled times since
// its last successful run (ADR-045 amendment 2). App-scoped; cron_id narrows
// it to one cron, otherwise it reports the app's latest enabled cron.
// Webhook action only, gt or gte, production only
// (alert_rules_cron_missed_runs_chk).
const AlertMetricCronMissedRuns = "cron_missed_runs"

// ValidateCronMissedRunsAlert checks a cron_missed_runs rule as it will be
// stored: on an app, in production, gt or gte, and a whole-number threshold
// below api.CronMissedRunsMax.
func ValidateCronMissedRunsAlert(metric, comparison string, threshold float64, appID, environmentID string) *Problem {
	if metric != AlertMetricCronMissedRuns {
		return nil
	}
	switch {
	case appID == "":
		return ErrAlertRuleInvalid("cron_missed_runs alerts require an app")
	case environmentID != "":
		return ErrAlertRuleInvalid("cron_missed_runs alerts watch production crons; create the rule without --env")
	case comparison != "gt" && comparison != "gte":
		return ErrAlertRuleInvalid("cron_missed_runs alerts use comparison gt or gte")
	case threshold < 0 || threshold >= CronMissedRunsMax || threshold != float64(int(threshold)):
		return ErrAlertRuleInvalid(fmt.Sprintf("cron_missed_runs threshold is a whole number of scheduled times from 0 to %d", CronMissedRunsMax-1))
	}
	return nil
}

// AlertJobNameMaxBytes bounds a job_failures rule's job filter, like
// alert_rules_job_name_chk (ADR-045 amendment 1).
const AlertJobNameMaxBytes = 128

// AlertFailureNotes caps how many failures one boot_failures, job_failures
// or failed_invocations notification lists (ADR-045 amendment 1), and how
// many late crons a cron_missed_runs notification names (amendment 2).
const AlertFailureNotes = 5
