package api

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Hosted agent alert metrics (ADR-20261225110748, ADR-20261222121500
// amendments 5 and 8). All are rules of an app, in production, with webhook
// action only; agent_name narrows them to one agent. All but the average score
// use gt or gte (alert_rules_agent_metrics_chk).
const (
	// AlertMetricAgentRunFailures counts the runs that failed, timed out or
	// ran out of memory in the window, dev and test runs apart: those of the
	// agents the app declares and of the account's agents that no app does.
	AlertMetricAgentRunFailures = "agent_run_failures"
	// AlertMetricAgentMissedRuns counts a schedule's times since its last
	// successful run. Without agent_name it reports the app's worst schedule.
	AlertMetricAgentMissedRuns = "agent_missed_runs"
	// AlertMetricAgentRunLoops counts the runs first seen in the window
	// making the same tool calls with the same results over and over, of the
	// agents agent_run_failures counts, dev and test runs apart.
	AlertMetricAgentRunLoops = "agent_run_loops"
	// AlertMetricAgentRunSpend is the model spend, in dollars, of the runs of
	// those agents that spent in the window, dev and test runs included.
	AlertMetricAgentRunSpend = "agent_run_spend_usd"
	// AlertMetricAgentRunScore is the average score, from 0 to 1, of the runs
	// of those agents that were scored in the window, dev and test runs apart
	// (ADR-20261222121500 amendment 8). It uses lt or lte, and fires only
	// with AgentRunScoreAlertRunsMin scored runs. agent_score_name narrows it
	// to one score (alert_rules_agent_score_chk).
	AlertMetricAgentRunScore = "agent_run_score_avg"
)

// Alert metrics about agents that run outside Gregale (ADR-20261228150000
// amendment 1), read from the traces they send. Their rules have the shape of
// the hosted agents' rules (alert_rules_agent_trace_chk) and watch all of the
// account's outside agents, whatever app they are made on; agent_name, which
// may be any text, narrows them to one.
const (
	AlertMetricAgentTraceFailures = "agent_trace_failures"
	// AlertMetricAgentTraceLoops needs recorded content, as loops do.
	AlertMetricAgentTraceLoops = "agent_trace_loops"
	// AlertMetricAgentTraceCost is an estimate at list price, in dollars.
	AlertMetricAgentTraceCost  = "agent_trace_cost_usd"
	AlertMetricAgentTraceScore = "agent_trace_score_avg"
)

// IsAgentTraceAlertMetric reports a metric about outside agents.
func IsAgentTraceAlertMetric(metric string) bool {
	switch metric {
	case AlertMetricAgentTraceFailures, AlertMetricAgentTraceLoops, AlertMetricAgentTraceCost, AlertMetricAgentTraceScore:
		return true
	}
	return false
}

// IsAgentScoreAlertMetric reports an average score, which may name one.
func IsAgentScoreAlertMetric(metric string) bool {
	return metric == AlertMetricAgentRunScore || metric == AlertMetricAgentTraceScore
}

// ValidAlertAgentName reports whether a rule of metric may name the agent.
func ValidAlertAgentName(metric, name string) bool {
	if IsAgentTraceAlertMetric(metric) {
		return name != "" && len(name) <= AgentTraceNameMaxBytes && utf8.ValidString(name) && !strings.ContainsFunc(name, unicode.IsControl)
	}
	return ValidAgentName(name)
}

// IsAgentAlertMetric reports a metric about agents, hosted or outside.
func IsAgentAlertMetric(metric string) bool {
	switch metric {
	case AlertMetricAgentRunFailures, AlertMetricAgentMissedRuns, AlertMetricAgentRunLoops, AlertMetricAgentRunSpend, AlertMetricAgentRunScore:
		return true
	}
	return IsAgentTraceAlertMetric(metric)
}

// ValidAgentName reports whether name can name a hosted agent.
func ValidAgentName(name string) bool { return workflowAgentName.MatchString(name) }

// ValidateAgentAlert checks an agent rule as it will be stored: on an app, in
// production, gt or gte, or lt or lte for a score. An agent_missed_runs threshold is also a whole number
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
	case IsAgentScoreAlertMetric(metric) && comparison != "lt" && comparison != "lte":
		return ErrAlertRuleInvalid(metric + " alerts use comparison lt or lte: they fire when the average is low")
	case IsAgentScoreAlertMetric(metric) && (threshold < 0 || threshold > 1):
		return ErrAlertRuleInvalid(metric + " threshold is an average score from 0 to 1")
	case !IsAgentScoreAlertMetric(metric) && comparison != "gt" && comparison != "gte":
		return ErrAlertRuleInvalid(metric + " alerts use comparison gt or gte")
	case metric == AlertMetricAgentMissedRuns && (threshold < 0 || threshold >= CronMissedRunsMax || threshold != float64(int(threshold))):
		return ErrAlertRuleInvalid(fmt.Sprintf("agent_missed_runs threshold is a whole number of scheduled times from 0 to %d", CronMissedRunsMax-1))
	}
	return nil
}
