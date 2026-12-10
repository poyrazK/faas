package promql

import (
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/internal/gatewayinventory"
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
	return cacheActivityIncrease(appID, ruleID, cacheRefreshWakeOutcome, window, from)
}

// CacheRefreshWakeAlertQuery returns a total when the selected window has
// compatible wake telemetry and all serving gateways are being scraped.
func CacheRefreshWakeAlertQuery(appID, ruleID, window string, from time.Time) string {
	return "(sum(" + CacheRefreshWakeIncrease(appID, ruleID, window, from) + ") or on() vector(0)) and on() " +
		cacheActivityTelemetryCoverage(appID, ruleID, cacheRefreshWakeOutcome, window, from)
}

// CacheActivityQuery returns per-rule totals when gateway telemetry is
// available. An unlabeled zero represents available telemetry with no activity.
func CacheActivityQuery(appID, window string, from time.Time) string {
	return "(sum by (rule, outcome) (" + CacheActivityIncrease(appID, window, from) +
		") or on() vector(0)) and on() " + cacheActivityTelemetryCoverage(appID, "", cacheActivityDisplayOutcomes, window, from)
}

// CacheRuleActivityQuery returns per-series counts for the selected outcomes
// when the rule's telemetry is complete.
func CacheRuleActivityQuery(appID, ruleID, outcomes string, window time.Duration, from time.Time) string {
	selector := fmt.Sprintf(`,outcome=~%q`, outcomes)
	span := fmt.Sprintf("%ds", int64(window/time.Second))
	return "(" + cacheActivityIncrease(appID, ruleID, selector, span, from) + ") and on() " +
		cacheActivityTelemetryCoverage(appID, ruleID, selector, span, from)
}

func cacheActivityWindowStart(from time.Time) string {
	return fmt.Sprintf("%f", float64(from.UnixNano())/float64(time.Second))
}

func cacheActivityTelemetryCoverage(appID, ruleID, outcomeSelector, window string, from time.Time) string {
	series, created := cacheActivitySelectors(appID, ruleID, outcomeSelector)
	generated, _ := cacheActivitySelectors(appID, ruleID, outcomeSelector+`,cache_activity_generation!=""`)
	start := cacheActivityWindowStart(from)
	// A generation can first report a positive count anywhere in the window,
	// including when a gateway joins. It needs a baseline or an earlier
	// compatible scrape that proves the generation started in the window.
	// For monotonic generations the minimum is the first in-window value.
	ambiguous := fmt.Sprintf(
		`((((count_over_time(%[1]s[%[2]s]) == 1) and (last_over_time(%[1]s[%[2]s]) > 0))`+
			` or (min_over_time(%[3]s[%[2]s]) > 0))`+
			` unless ignoring(outcome) %[4]s unless %[5]s)`,
		series, window, generated, cacheActivityNewGenerations(created, window, from),
		cacheActivityBoundaryIncrease(appID, ruleID, outcomeSelector, window, start))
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
	// Recent healthy scrapes alone cannot establish coverage after a collector
	// starts with empty storage. Require a compatible scrape at the cutoff or
	// just before it, within two normal scrape intervals.
	windowStart := fmt.Sprintf(`((timestamp(%[1]s @ %[3]s) >= %[3]s - 30) and (%[1]s @ %[3]s == 1) and (%[2]s @ %[3]s == 1))`,
		supported, targets, start)
	// A compatible gateway emits one marker with value 1 per successful
	// scrape. A surplus of successful scrapes means the window still spans
	// an incompatible gateway, even if it has since upgraded or left.
	historyGap := fmt.Sprintf(`(sum(sum_over_time(%s[%s])) > (sum(sum_over_time(%s[%s])) or on() vector(0)))`, targets, window, supported, window)
	const dropped = `gateway_response_cache_activity_last_drop_timestamp_seconds{job="gatewayd-internal"}`
	appDropped := fmt.Sprintf(`gateway_response_cache_activity_app_last_drop_timestamp_seconds{job="gatewayd-internal",app=%q}`, appID)
	// A new process can appear between two successful scrapes. Use the
	// process marker as an identity, independent of the gateway's clock.
	// Include the cutoff sample, which some Prometheus versions exclude
	// from the range. Unexported wakes on the old process are unknowable.
	const process = `gateway_response_cache_activity_start_timestamp_seconds{job="gatewayd-internal"}`
	restartGap := fmt.Sprintf(`((max_over_time(faas_cache_activity_restart_gap[%[1]s]) > 0) or (changes(%[2]s[%[1]s]) > 0) or (last_over_time(%[2]s[%[1]s]) != (%[2]s @ %[3]s)))`, window, process, start)
	// Edges can still send requests to a departed gateway using cached
	// inventory. At the cutoff, look back through that lease plus two scrape
	// intervals to include traffic the gateway could serve after its last scrape.
	departureLookback := int64((gatewayinventory.MaxAge + 30*time.Second) / time.Second)
	departedGap := fmt.Sprintf(`((present_over_time(%[1]s[%[2]s]) or present_over_time(%[1]s[%[3]ds] @ %[4]s)) unless %[1]s)`, targets, window, departureLookback, start)
	baselineGap := cacheActivityBaselineGap(window, start)
	evictionGap := fmt.Sprintf(`(max_over_time(faas_cache_activity_eviction_gap[%s]) > 0)`, window)
	// Discovery can keep an unsampled target in service until it is removed.
	// Its last known discovery gap can therefore outlast its last up sample.
	unscrapedGap := cacheActivityUnscrapedGatewayGap(window, start, departureLookback)
	discoveryGap := fmt.Sprintf(`((max_over_time(faas_cache_activity_discovery_gap[%s]) > 0) or (max_over_time(faas_cache_activity_discovery_gap[%ds] @ %s) > 0))`, window, departureLookback, start)
	dropGap := "(" + cacheActivityDropGap(dropped, window, start) + " or " + cacheActivityDropGap(appDropped, window, start) + ")"
	return "((" + split + " or on() " + singleBox + ") and on() " + windowStart + " unless on() (" +
		strings.Join([]string{stale, unsupported, historyGap, restartGap, departedGap, baselineGap, evictionGap, discoveryGap, unscrapedGap, dropGap}, " or on() ") + "))"
}

// The gateway's current process must match every retained identity from the
// gap. The separate restart, cutoff and eviction checks still apply when
// the process survives but cannot establish a complete count.
func cacheActivityUnscrapedGatewayGap(window, start string, lookback int64) string {
	const series = "faas_cache_activity_unscraped_gateway_process_start_timestamp_seconds"
	current := `max by (node_id, instance) ((gateway_response_cache_activity_start_timestamp_seconds{job="gatewayd-internal",gateway_topology!="single-box"} > 0) and ((up{job="gatewayd-internal",gateway_topology!="single-box"} == 1) and (time() - timestamp(up{job="gatewayd-internal",gateway_topology!="single-box"}) <= 30)))`
	unresolved := func(samples string) string {
		return fmt.Sprintf(`((min_over_time(%[1]s) unless (min_over_time(%[1]s) == on (node_id, instance) group_left() (%[2]s))) or (max_over_time(%[1]s) unless (max_over_time(%[1]s) == on (node_id, instance) group_left() (%[2]s))))`, samples, current)
	}
	return "(" + unresolved(series+"["+window+"]") + " or " + unresolved(fmt.Sprintf("%s[%ds] @ %s", series, lookback, start)) + ")"
}

// Compare drop markers across collector samples using their values as change
// markers. A transition to zero is a reset. Keep positive observations
// that differ from the pre-window sample, even when a later reset clears them.
func cacheActivityDropGap(selector, window, start string) string {
	return fmt.Sprintf(
		`((changes(%[1]s[%[2]s]) > (last_over_time(%[1]s[%[2]s]) == bool 0))`+
			` or ((max_over_time(%[1]s[%[2]s]) > 0)`+
			` unless (max_over_time(%[1]s[%[2]s]) == (%[1]s @ %[3]s))))`,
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
	return cacheActivityIncrease(appID, "", cacheActivityDisplayOutcomes, window, from)
}

func cacheActivitySelectors(appID, ruleID, outcomeSelector string) (series, created string) {
	labels := fmt.Sprintf("app=%q", appID)
	if ruleID != "" {
		labels += fmt.Sprintf(",rule=%q", ruleID)
	}
	return `gateway_response_cache_rule_activity_total{` + labels + outcomeSelector + `}`,
		`gateway_response_cache_rule_activity_created_timestamp_seconds{` + labels + `}`
}

func cacheActivityIncrease(appID, ruleID, outcomeSelector, window string, from time.Time) string {
	series, created := cacheActivitySelectors(appID, ruleID, outcomeSelector)
	// Include an initial count only when a collector scrape establishes
	// that the generation started in this window. Use a boundary delta
	// for existing series and keep increase for legacy series and resets.
	return fmt.Sprintf(
		`(max_over_time(%[1]s[%[2]s]) and ignoring(outcome) %[3]s unless (resets(%[1]s[%[2]s]) > 0))`+
			` or %[4]s or increase(%[1]s[%[2]s])`,
		series, window, cacheActivityNewGenerations(created, window, from),
		cacheActivityBoundaryIncrease(appID, ruleID, outcomeSelector, window, cacheActivityWindowStart(from)))
}

const cacheActivityBoundaryLookahead = 30 * time.Second

func cacheActivityNewGenerations(created, window string, from time.Time) string {
	const supported = `gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal"}`
	start := cacheActivityWindowStart(from)
	boundary := cacheActivityWindowStart(from.Add(cacheActivityBoundaryLookahead))
	// The marker value is a gateway clock reading. Use only its presence
	// and the collector timestamps to identify counter lifetimes.
	return fmt.Sprintf(
		`((last_over_time(%[1]s[%[2]s]) and ignoring(app,rule,cache_activity_generation)`+
			` ((timestamp(%[3]s @ %[5]s) >= %[4]s) and (%[3]s @ %[5]s == 1)))`+
			` unless (last_over_time(%[1]s[30s] @ %[5]s) or (%[1]s @ %[4]s)))`,
		created, window, supported, start, boundary)
}

func cacheActivityBoundaryIncrease(appID, ruleID, outcomeSelector, window, start string) string {
	series, _ := cacheActivitySelectors(appID, ruleID, outcomeSelector+`,cache_activity_generation!=""`)
	// A sample at the cutoff is a baseline. A recent earlier sample also
	// works when the first in-window sample proves the counter did not change
	// across the cutoff. An increase across those samples has uncertain timing.
	baseline := fmt.Sprintf(
		`(%[1]s @ %[3]s and ((timestamp(%[1]s @ %[3]s) == %[3]s)`+
			` or ((timestamp(%[1]s @ %[3]s) >= %[3]s - 30) and (min_over_time(%[1]s[%[2]s]) == (%[1]s @ %[3]s)))))`,
		series, window, start)
	return fmt.Sprintf(
		`(((last_over_time(%[1]s[%[2]s]) - %[3]s) >= 0)`+
			` unless (resets(%[1]s[%[2]s]) > 0))`, series, window, baseline)
}
