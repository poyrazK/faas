package promql

import (
	"fmt"
	"strings"
	"time"
)

// CacheRefreshWakeIncrease returns wake counts by gateway generation and rule.
// An empty rule ID selects all rules on the app. Window comes from the
// caller's supported Prometheus range durations.
func CacheRefreshWakeIncrease(appID, ruleID, window string, from time.Time) string {
	start := float64(from.UnixNano()) / float64(time.Second)
	return cacheActivityIncrease(appID, ruleID, `,outcome="automatic_refresh_wake"`, window, fmt.Sprintf("%f", start))
}

// CacheRefreshWakeAlertQuery returns a total when the selected window has
// compatible wake telemetry and all serving gateways are being scraped.
func CacheRefreshWakeAlertQuery(appID, ruleID, window string, from time.Time) string {
	start := float64(from.UnixNano()) / float64(time.Second)
	return "(sum(" + CacheRefreshWakeIncrease(appID, ruleID, window, from) + ") or on() vector(0)) and on() " +
		cacheGatewayTelemetryCoverage(appID, window, fmt.Sprintf("%f", start))
}

// CacheActivityQuery returns per-rule totals when gateway telemetry is
// available. An unlabeled zero represents available telemetry with no activity.
func CacheActivityQuery(appID, window string, from time.Time) string {
	start := float64(from.UnixNano()) / float64(time.Second)
	return "(sum by (rule, outcome) (" + CacheActivityIncrease(appID, window, from) +
		") or on() vector(0)) and on() " + cacheGatewayTelemetryCoverage(appID, window, fmt.Sprintf("%f", start))
}

// CacheActivityWindowCoverage checks whether an app's cache activity telemetry
// is complete for the window ending at the Prometheus evaluation time.
func CacheActivityWindowCoverage(appID string, window time.Duration) string {
	seconds := int64(window / time.Second)
	return cacheGatewayTelemetryCoverage(appID, fmt.Sprintf("%ds", seconds), fmt.Sprintf("(time() - %d)", seconds))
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
	// A recovered outage can split the window boundary or last long enough
	// for the gateway to discard idle counters before exporting them.
	baselineGap := fmt.Sprintf(`(min_over_time(faas_cache_activity_recovered_gap_start_timestamp_seconds[%s]) <= %s)`, window, start)
	evictionGap := fmt.Sprintf(`(max_over_time(faas_cache_activity_eviction_gap[%s]) > 0)`, window)
	discoveryGap := fmt.Sprintf(`(max_over_time(faas_cache_activity_discovery_gap[%s]) > 0)`, window)
	dropGap := fmt.Sprintf(`((max_over_time(%s[%s]) > %s) or (max_over_time(%s[%s]) > %s))`,
		dropped, window, start, appDropped, window, start)
	return "((" + split + " or on() " + singleBox + ") unless on() (" +
		strings.Join([]string{stale, unsupported, historyGap, restartGap, departedGap, baselineGap, evictionGap, discoveryGap, dropGap}, " or on() ") + "))"
}

// CacheActivityIncrease returns counts for every outcome in the cache activity view.
func CacheActivityIncrease(appID, window string, from time.Time) string {
	start := float64(from.UnixNano()) / float64(time.Second)
	return cacheActivityIncrease(appID, "", "", window, fmt.Sprintf("%f", start))
}

// CacheRuleActivityIncrease counts selected outcomes for a rule over the
// full window ending at the Prometheus evaluation time.
func CacheRuleActivityIncrease(appID, ruleID, outcomes string, window time.Duration) string {
	selector := fmt.Sprintf(`,outcome=~%q`, outcomes)
	seconds := int64(window / time.Second)
	return cacheActivityIncrease(appID, ruleID, selector, fmt.Sprintf("%ds", seconds), fmt.Sprintf("(time() - %d)", seconds))
}

func cacheActivityIncrease(appID, ruleID, outcomeSelector, window, start string) string {
	labels := fmt.Sprintf("app=%q", appID)
	if ruleID != "" {
		labels += fmt.Sprintf(",rule=%q", ruleID)
	}
	series := `gateway_response_cache_rule_activity_total{` + labels + outcomeSelector + `}`
	created := `gateway_response_cache_rule_activity_created_timestamp_seconds{` + labels + `}`
	// Include the first observed count when the series was created inside the
	// window. New gateways use a distinct label set for each counter lifetime.
	// Fall back to increase for older series and any observed resets.
	return fmt.Sprintf(`(max_over_time(%[1]s[%[2]s]) and ignoring(outcome) (last_over_time(%[3]s[%[2]s]) > %[4]s) unless (resets(%[1]s[%[2]s]) > 0)) or increase(%[1]s[%[2]s])`,
		series, window, created, start)
}
