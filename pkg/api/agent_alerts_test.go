// adr: 20261225110748 — an agent rule is a production app rule, gt or gte,
// webhook only, behind the agents capability.
package api

import "testing"

func TestValidateAgentAlert(t *testing.T) {
	for _, tc := range []struct {
		name, metric, comparison string
		threshold                float64
		appID, environmentID     string
		ok                       bool
	}{
		{"failures", AlertMetricAgentRunFailures, "gt", 0, "app", "", true},
		{"failures in a share of a run", AlertMetricAgentRunFailures, "gte", 2.5, "app", "", true},
		{"missed", AlertMetricAgentMissedRuns, "gte", 2, "app", "", true},
		{"missed at the cap", AlertMetricAgentMissedRuns, "gte", CronMissedRunsMax, "app", "", false},
		{"missed part of a time", AlertMetricAgentMissedRuns, "gte", 1.5, "app", "", false},
		{"missed below zero", AlertMetricAgentMissedRuns, "gt", -1, "app", "", false},
		{"no app", AlertMetricAgentRunFailures, "gt", 0, "", "", false},
		{"a stage", AlertMetricAgentMissedRuns, "gt", 0, "app", "env-1", false},
		{"lt", AlertMetricAgentRunFailures, "lt", 1, "app", "", false},
		{"a baseline", AlertMetricAgentMissedRuns, AlertComparisonAboveBaseline, 2, "app", "", false},
		{"low score", AlertMetricAgentRunScore, "lt", 0.7, "app", "", true},
		{"high score", AlertMetricAgentRunScore, "gt", 0.7, "app", "", false},
		{"score over one", AlertMetricAgentRunScore, "lte", 70, "app", "", false},
		{"outside failures", AlertMetricAgentTraceFailures, "gte", 1, "app", "", true},
		{"outside cost on a stage", AlertMetricAgentTraceCost, "gt", 1, "app", "env-1", false},
		{"outside loops, lt", AlertMetricAgentTraceLoops, "lt", 1, "app", "", false},
		{"low outside score", AlertMetricAgentTraceScore, "lte", 0.7, "app", "", true},
		{"high outside score", AlertMetricAgentTraceScore, "gte", 0.7, "app", "", false},
		{"another metric", AlertMetricJobFailures, "lt", 2.5, "", "env-1", true},
	} {
		if p := ValidateAgentAlert(tc.metric, tc.comparison, tc.threshold, tc.appID, tc.environmentID); (p == nil) != tc.ok {
			t.Errorf("%s: problem %+v, want ok %v", tc.name, p, tc.ok)
		}
	}
}

func TestAgentAlertMetrics(t *testing.T) {
	for _, metric := range []string{AlertMetricAgentRunFailures, AlertMetricAgentMissedRuns, AlertMetricAgentTraceFailures, AlertMetricAgentTraceLoops, AlertMetricAgentTraceCost, AlertMetricAgentTraceScore} {
		if capability, ok := AlertMetricCapability(metric); !ok || capability != "agents" {
			t.Errorf("%s capability %q %v", metric, capability, ok)
		}
		for action, want := range map[string]bool{"": true, "webhook": true, "rollback": false, "demote": false, "promote": false} {
			if got := AlertRuleActionAllowedForMetric(metric, action); got != want {
				t.Errorf("%s action %q allowed = %v", metric, action, got)
			}
		}
		if got := AlertMetricActionRestriction(metric); got != "agent alerts support webhook action only" {
			t.Errorf("%s restriction %q", metric, got)
		}
		if !containsString(AllowedAlertRuleMetrics, metric) {
			t.Errorf("%s is not an allowed metric", metric)
		}
	}
	for name, want := range map[string]bool{"triage": true, "pr-triage-2": true, "": false, "Triage": false, "2nd": false, "a.b": false} {
		if got := ValidAgentName(name); got != want {
			t.Errorf("ValidAgentName(%q) = %v", name, got)
		}
	}
}

func TestValidAlertAgentName(t *testing.T) {
	for _, tc := range []struct {
		metric, name string
		want         bool
	}{
		{AlertMetricAgentRunFailures, "triage", true}, {AlertMetricAgentRunFailures, "Support Bot", false},
		{AlertMetricAgentTraceFailures, "Support Bot", true}, {AlertMetricAgentTraceFailures, "", false},
		{AlertMetricAgentTraceFailures, "two\nlines", false}, {AlertMetricAgentTraceFailures, "\xff", false},
	} {
		if got := ValidAlertAgentName(tc.metric, tc.name); got != tc.want {
			t.Errorf("%s %q = %v", tc.metric, tc.name, got)
		}
	}
}
