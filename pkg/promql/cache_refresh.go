package promql

import (
	"fmt"
	"time"
)

// CacheRefreshWakeIncrease returns wake counts by gateway generation and rule.
// An empty rule ID selects all rules on the app. Window comes from the
// caller's supported Prometheus range durations.
func CacheRefreshWakeIncrease(appID, ruleID, window string, from time.Time) string {
	start := float64(from.UnixNano()) / float64(time.Second)
	return cacheActivityIncrease(appID, ruleID, `,outcome="automatic_refresh_wake"`, window, fmt.Sprintf("%f", start))
}

// CacheRefreshWakeAlertQuery requires scrape health and automatic-wake
// telemetry support across the serving gateways. Split fleets also require
// discovery coverage.
func CacheRefreshWakeAlertQuery(appID, ruleID, window string, from time.Time) string {
	const splitTargets = `up{job="gatewayd-internal",gateway_topology!="single-box"}`
	const split = `(min(` + splitTargets + `) == 1 and on() (faas_compute_metrics_scrape_coverage:by_job{job="gatewayd-internal"} >= 1))`
	const singleBox = `(min(up{job="gatewayd-internal",gateway_topology="single-box"}) == 1 unless on() ` + splitTargets + `)`
	const unsupported = `(up{job="gatewayd-internal"} unless (gateway_response_cache_automatic_wake_telemetry_supported{job="gatewayd-internal"} == 1))`
	return "sum(" + CacheRefreshWakeIncrease(appID, ruleID, window, from) + ") and on() ((" + split + " or on() " + singleBox + ") unless on() " + unsupported + ")"
}

// CacheActivityIncrease returns counts for every outcome in the cache activity view.
func CacheActivityIncrease(appID, window string, from time.Time) string {
	start := float64(from.UnixNano()) / float64(time.Second)
	return cacheActivityIncrease(appID, "", "", window, fmt.Sprintf("%f", start))
}

// HourlyCacheActivityIncrease counts the selected outcomes from the start of
// each hour evaluated by the impact report's subquery.
func HourlyCacheActivityIncrease(appID, ruleID, outcomes string) string {
	selector := fmt.Sprintf(`,outcome=~%q`, outcomes)
	return cacheActivityIncrease(appID, ruleID, selector, "1h", "(time() - 3600)")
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
