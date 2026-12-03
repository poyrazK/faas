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
	return cacheRefreshWakeIncrease(appID, ruleID, window, fmt.Sprintf("%f", start))
}

// HourlyCacheRefreshWakeIncrease uses the start of each hour evaluated by a
// subquery, so a new generation's initial wake count is included once.
func HourlyCacheRefreshWakeIncrease(appID, ruleID string) string {
	return cacheRefreshWakeIncrease(appID, ruleID, "1h", "(time() - 3600)")
}

func cacheRefreshWakeIncrease(appID, ruleID, window, start string) string {
	labels := fmt.Sprintf("app=%q", appID)
	if ruleID != "" {
		labels += fmt.Sprintf(",rule=%q", ruleID)
	}
	series := `gateway_response_cache_rule_activity_total{` + labels + `,outcome="refresh_wake"}`
	created := `gateway_response_cache_rule_activity_created_timestamp_seconds{` + labels + `}`
	// Count the first observed wake when the creation timestamp places the
	// series inside the window. A gateway restart creates a separate label
	// set. Use increase for older series and counters reset by idle eviction.
	return fmt.Sprintf(`(max_over_time(%[1]s[%[2]s]) and ignoring(outcome) (last_over_time(%[3]s[%[2]s]) > %[4]s) unless (resets(%[1]s[%[2]s]) > 0)) or increase(%[1]s[%[2]s])`,
		series, window, created, start)
}
