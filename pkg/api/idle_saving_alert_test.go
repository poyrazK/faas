package api

import "testing"

// Idle saving alerts (ADR-20261107122928 amendment 10) are production app
// rules, gt or gte, on the 24h window the estimate reads, webhook action only.
func TestValidateIdleSavingAlert(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		metric, comparison, window string
		appID, environmentID       string
		ok                         bool
	}{
		{"sleep gte on an app", AlertMetricSleepSaving, "gte", "24h", "app-1", "", true},
		{"ram gt on an app", AlertMetricRAMSaving, "gt", "24h", "app-1", "", true},
		{"no app", AlertMetricSleepSaving, "gte", "24h", "", "", false},
		{"stage", AlertMetricRAMSaving, "gte", "24h", "app-1", "env-1", false},
		{"lt", AlertMetricSleepSaving, "lt", "24h", "app-1", "", false},
		{"another window", AlertMetricRAMSaving, "gte", "1h", "app-1", "", false},
		{"other metrics pass through", "oom_kills", "lt", "1h", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidateIdleSavingAlert(tc.metric, tc.comparison, tc.window, tc.appID, tc.environmentID)
			if (got == nil) != tc.ok {
				t.Fatalf("ValidateIdleSavingAlert = %v, want ok=%v", got, tc.ok)
			}
		})
	}
	for _, m := range []string{AlertMetricSleepSaving, AlertMetricRAMSaving} {
		if !AlertRuleActionAllowedForMetric(m, "webhook") || AlertRuleActionAllowedForMetric(m, "rollback") {
			t.Fatalf("%s: want webhook action only", m)
		}
		if AlertMetricActionRestriction(m) != "idle saving alerts support webhook action only" {
			t.Fatalf("%s restriction = %q", m, AlertMetricActionRestriction(m))
		}
		if AlertThresholdUnreachable(m, "lt", 0) == "" {
			t.Fatalf("%s lt 0 should be unreachable", m)
		}
		if !containsString(AllowedAlertRuleMetrics, m) {
			t.Fatalf("%s missing from AllowedAlertRuleMetrics", m)
		}
	}
}
