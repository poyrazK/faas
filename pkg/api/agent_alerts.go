package api

import "fmt"

// Hosted agent alert metrics (ADR-20261225110748). Both are rules of an app,
// in production, with webhook action only, gt or gte
// (alert_rules_agent_metrics_chk); agent_name narrows them to one agent.
const (
	// AlertMetricAgentRunFailures counts the runs that failed, timed out or
	// ran out of memory in the window, dev and test runs apart: those of the
	// agents the app declares and of the account's agents that no app does.
	AlertMetricAgentRunFailures = "agent_run_failures"
	// AlertMetricAgentMissedRuns counts a schedule's times since its last
	// successful run. Without agent_name it reports the app's worst schedule.
	AlertMetricAgentMissedRuns = "agent_missed_runs"
)

// IsAgentAlertMetric reports a metric about hosted agents.
func IsAgentAlertMetric(metric string) bool {
	return metric == AlertMetricAgentRunFailures || metric == AlertMetricAgentMissedRuns
}

// ValidAgentName reports whether name can name a hosted agent.
func ValidAgentName(name string) bool { return workflowAgentName.MatchString(name) }

// ValidateAgentAlert checks an agent rule as it will be stored: on an app, in
// production, gt or gte. An agent_missed_runs threshold is also a whole number
// below CronMissedRunsMax, where the count stops.
func ValidateAgentAlert(metric, comparison string, threshold float64, appID, environmentID string) *Problem {
	if !IsAgentAlertMetric(metric) {
		return nil
	}
	switch {
	case appID == "":
		return ErrAlertRuleInvalid(metric + " alerts require an app")
	case environmentID != "":
		return ErrAlertRuleInvalid(metric + " alerts watch production agents; create the rule without --environment")
	case comparison != "gt" && comparison != "gte":
		return ErrAlertRuleInvalid(metric + " alerts use comparison gt or gte")
	case metric == AlertMetricAgentMissedRuns && (threshold < 0 || threshold >= CronMissedRunsMax || threshold != float64(int(threshold))):
		return ErrAlertRuleInvalid(fmt.Sprintf("agent_missed_runs threshold is a whole number of scheduled times from 0 to %d", CronMissedRunsMax-1))
	}
	return nil
}
