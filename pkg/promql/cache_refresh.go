package promql

import (
	"fmt"
	"strings"
	"time"
)

const cacheRefreshWakeOutcome = `,outcome="automatic_refresh_wake"`

// Match the fields populated by edgerules.cacheActivityRows.
const cacheActivityDisplayOutcomes = `,outcome=~"edge_response|origin_request|automatic_refresh_wake|` +
	`bypass_credentials|bypass_request|eligible_get|route_wake|route_wake_expired|route_wake_missing|` +
	`route_wake_store_unavailable|wake_refilled|wake_refill_skipped|wake_refill_origin|wake_refill_used"`

// CacheRefreshWakeIncrease returns wake counts by gateway generation and rule.
// An empty rule ID selects all rules on the app. Window comes from the
// caller's supported Prometheus range durations.
func CacheRefreshWakeIncrease(appID, ruleID, window string, from time.Time) string {
	return cacheActivityIncrease(appID, ruleID, cacheRefreshWakeOutcome, window, cacheActivityWindowStart(from))
}

// CacheRefreshWakeAlertQuery returns a total when the selected window has
// compatible wake telemetry and all serving gateways are being scraped.
func CacheRefreshWakeAlertQuery(appID, ruleID, window string, from time.Time) string {
	return "(sum(" + CacheRefreshWakeIncrease(appID, ruleID, window, from) + ") or on() vector(0)) and on() " +
		cacheActivityTelemetryCoverage(appID, ruleID, cacheRefreshWakeOutcome, window, cacheActivityWindowStart(from))
}

// CacheActivityQuery returns per-rule totals when gateway telemetry is
// available. An unlabeled zero represents available telemetry with no activity.
func CacheActivityQuery(appID, window string, from time.Time) string {
	return "(sum by (rule, outcome) (" + CacheActivityIncrease(appID, window, from) +
		") or on() vector(0)) and on() " + cacheActivityTelemetryCoverage(appID, "", cacheActivityDisplayOutcomes, window, cacheActivityWindowStart(from))
}

// CacheRuleActivityQuery returns per-series counts for the selected outcomes
// when the rule's telemetry is complete.
func CacheRuleActivityQuery(appID, ruleID, outcomes string, window time.Duration, from time.Time) string {
	selector := fmt.Sprintf(`,outcome=~%q`, outcomes)
	span := fmt.Sprintf("%ds", int64(window/time.Second))
	start := cacheActivityWindowStart(from)
	return "(" + cacheActivityIncrease(appID, ruleID, selector, span, start) + ") and on() " +
		cacheActivityTelemetryCoverage(appID, ruleID, selector, span, start)
}

func cacheActivityWindowStart(from time.Time) string {
	return fmt.Sprintf("%f", float64(from.UnixNano())/float64(time.Second))
}

func cacheActivityTelemetryCoverage(appID, ruleID, outcomeSelector, window, start string) string {
	series, created := cacheActivitySelectors(appID, ruleID, outcomeSelector)
	// A single positive sample needs a boundary baseline or an in-window
	// creation timestamp to establish what accrued during the window.
	ambiguous := fmt.Sprintf(
		`(((count_over_time(%[1]s[%[3]s]) == 1) and (last_over_time(%[1]s[%[3]s]) > 0))`+
			` unless ignoring(outcome) (last_over_time(%[2]s[%[3]s]) > %[4]s) unless %[5]s)`,
		series, created, window, start, cacheActivityBoundaryIncrease(appID, ruleID, outcomeSelector, window, start))
	return "(" + cacheGatewayTelemetryCoverage(appID, window, start) + " unless on() " + ambiguous + ")"
}

func cacheGatewayTelemetryCoverage(appID, window, start string) string {
	const targets = `up{job="gatewayd-internal"}`
	const splitTargets = `up{job="gatewayd-internal",gateway_topology!="single-box"}`
	const split = `(min(` + splitTargets + `) == 1 and on() (faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"} >= 1) and on() (faas_cache_activity_discovery_gap == 0))`
	const singleBox = `(min(up{job="gatewayd-internal",gateway_topology="single-box"}) == 1 unless on() ` + splitTargets + `)`
	const supported = `gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal"}`
	const unsupported = `(` + targets + ` unless (` + supported + ` == 1))`
	// Instant selectors can reuse an old success while a silent outage is
	// still in progress. Allow two of the gateway's 15-second scrape intervals.
	const stale = `(time() - timestamp(` + targets + `) > 30)`
	// A compatible gateway emits one marker with value 1 per successful
	// scrape. A surplus of successful scrapes means the window still spans
	// an incompatible gateway, even if it has since upgraded or left.
	historyGap := fmt.Sprintf(`(sum(sum_over_time(%s[%s])) > (sum(sum_over_time(%s[%s])) or on() vector(0)))`, targets, window, supported, window)
	const dropped = `gateway_response_cache_activity_last_drop_timestamp_seconds{job="gatewayd-internal"}`
	appDropped := fmt.Sprintf(`gateway_response_cache_activity_app_last_drop_timestamp_seconds{job="gatewayd-internal",app=%q}`, appID)
	restartGap := fmt.Sprintf(`(max_over_time(faas_cache_activity_restart_gap[%s]) > 0)`, window)
	// The last raw scrape sample survives target removal. An offline target
	// that left before recovery can no longer export its outstanding activity.
	departedGap := fmt.Sprintf(`((last_over_time(%s[%s]) == 0) unless %s)`, targets, window, targets)
	baselineGap := cacheActivityBaselineGap(window, start)
	evictionGap := fmt.Sprintf(`(max_over_time(faas_cache_activity_eviction_gap[%s]) > 0)`, window)
	discoveryGap := fmt.Sprintf(`(max_over_time(faas_cache_activity_discovery_gap[%s]) > 0)`, window)
	dropGap := "(" + cacheActivityDropGap(dropped, window, start) + " or " + cacheActivityDropGap(appDropped, window, start) + ")"
	return "((" + split + " or on() " + singleBox + ") unless on() (" +
		strings.Join([]string{stale, unsupported, historyGap, restartGap, departedGap, baselineGap, evictionGap, discoveryGap, dropGap}, " or on() ") + "))"
}

// Compare drop markers across collector samples using their values as change
// markers. Gateway wall time can differ from the collector's window cutoffs.
func cacheActivityDropGap(selector, window, start string) string {
	return fmt.Sprintf(
		`((changes(%[1]s[%[2]s]) > 0) or (last_over_time(%[1]s[%[2]s]) != (%[1]s @ %[3]s))`+
			` or ((last_over_time(%[1]s[%[2]s]) > 0) unless (%[1]s @ %[3]s)))`,
		selector, window, start)
}

func cacheActivityBaselineGap(window, start string) string {
	const gapStart = "faas_cache_activity_recovered_gap_start_timestamp_seconds"
	const gapEnd = "faas_cache_activity_recovered_gap_end_timestamp_seconds"
	// Pair each gateway's start and end at the same rule evaluation. A late
	// evaluation may report a recovery that actually preceded the cutoff.
	gap := fmt.Sprintf(
		`((%[1]s <= %[3]s) and (timestamp(%[1]s) > %[3]s)`+
			` unless ((%[2]s <= %[3]s) and (timestamp(%[2]s) == timestamp(%[1]s))))`,
		gapStart, gapEnd, start)
	// Include the latest event even when it falls after the final 15s step.
	return fmt.Sprintf(`(present_over_time(%s[%s:15s]) or %s)`, gap, window, gap)
}

// CacheActivityIncrease returns counts for every outcome in the cache activity view.
func CacheActivityIncrease(appID, window string, from time.Time) string {
	return cacheActivityIncrease(appID, "", cacheActivityDisplayOutcomes, window, cacheActivityWindowStart(from))
}

func cacheActivitySelectors(appID, ruleID, outcomeSelector string) (series, created string) {
	labels := fmt.Sprintf("app=%q", appID)
	if ruleID != "" {
		labels += fmt.Sprintf(",rule=%q", ruleID)
	}
	return `gateway_response_cache_rule_activity_total{` + labels + outcomeSelector + `}`,
		`gateway_response_cache_rule_activity_created_timestamp_seconds{` + labels + `}`
}

func cacheActivityIncrease(appID, ruleID, outcomeSelector, window, start string) string {
	series, created := cacheActivitySelectors(appID, ruleID, outcomeSelector)
	// Include the first observed count for series created inside the window.
	// For older series, use the boundary delta when available. Keep increase
	// as the fallback for legacy series, missing baselines and observed resets.
	return fmt.Sprintf(
		`(max_over_time(%[1]s[%[2]s]) and ignoring(outcome) (last_over_time(%[3]s[%[2]s]) > %[4]s) unless (resets(%[1]s[%[2]s]) > 0))`+
			` or %[5]s or increase(%[1]s[%[2]s])`,
		series, window, created, start, cacheActivityBoundaryIncrease(appID, ruleID, outcomeSelector, window, start))
}

func cacheActivityBoundaryIncrease(appID, ruleID, outcomeSelector, window, start string) string {
	series, _ := cacheActivitySelectors(appID, ruleID, outcomeSelector+`,cache_activity_generation!=""`)
	// Generation labels identify monotonic lifetimes. Use a nearby pre-window
	// sample so a burst visible on the first in-window scrape is counted.
	return fmt.Sprintf(
		`(((last_over_time(%[1]s[%[2]s]) - (%[1]s @ %[3]s and (timestamp(%[1]s @ %[3]s) >= %[3]s - 30))) >= 0)`+
			` unless (resets(%[1]s[%[2]s]) > 0))`, series, window, start)
}
