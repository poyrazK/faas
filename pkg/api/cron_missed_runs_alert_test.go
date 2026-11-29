package api

import "testing"

// cron_missed_runs (ADR-045 amendment 2) is a production app rule, gt or
// gte, with a whole-number threshold, webhook action only.
func TestValidateCronMissedRunsAlert(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		comparison           string
		threshold            float64
		appID, environmentID string
		ok                   bool
	}{
		{"gte on an app", "gte", 3, "app-1", "", true},
		{"gt zero", "gt", 0, "app-1", "", true},
		{"no app", "gte", 3, "", "", false},
		{"stage", "gte", 3, "app-1", "env-1", false},
		{"lt", "lt", 3, "app-1", "", false},
		{"fraction", "gte", 2.5, "app-1", "", false},
		{"negative", "gte", -1, "app-1", "", false},
		{"at the cap", "gte", CronMissedRunsMax, "app-1", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ValidateCronMissedRunsAlert(AlertMetricCronMissedRuns, tc.comparison, tc.threshold, tc.appID, tc.environmentID)
			if (p == nil) != tc.ok {
				t.Fatalf("problem %+v, want ok %v", p, tc.ok)
			}
		})
	}
	if p := ValidateCronMissedRunsAlert(AlertMetricJobFailures, "lt", 2.5, "", "env-1"); p != nil {
		t.Fatalf("other metric refused: %+v", p)
	}
	for action, want := range map[string]bool{"": true, "webhook": true, "rollback": false, "demote": false, "promote": false} {
		if got := AlertRuleActionAllowedForMetric(AlertMetricCronMissedRuns, action); got != want {
			t.Errorf("action %q allowed = %t, want %t", action, got, want)
		}
	}
	if got := AlertMetricActionRestriction(AlertMetricCronMissedRuns); got != "missed cron run alerts support webhook action only" {
		t.Errorf("restriction %q", got)
	}
}
