// adr: 20261228150000
package alerts

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agenttrace/estimate"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// Alerts about agents that run outside Gregale (amendment 1): their failed
// traces, loops, estimated cost and average score.

func (e *Evaluator) observeAgentTraceAlert(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	seen, ok := e.agentTraces(ctx, rule, 1)
	if !ok {
		return 0, false, skipDegraded
	}
	value := seen.Value
	switch {
	case rule.Metric == state.AlertMetricAgentTraceCost:
		value = value / estimate.MicrosPerMillicent / millicentsPerDollar
	case rule.Metric == state.AlertMetricAgentTraceScore && seen.Traces < api.AgentRunScoreAlertRunsMin:
		return value, false, skipInsufficient
	}
	return value, compareFloat(value, rule.Comparison, rule.Threshold), ""
}

func (e *Evaluator) agentTraces(ctx context.Context, rule state.AlertRule, limit int) (state.AgentTraceObservation, bool) {
	store, ok := optional.As[state.AgentTraceAlertStore](e.store)
	if !ok || rule.AppID == "" || rule.EnvironmentID != "" {
		return state.AgentTraceObservation{}, false
	}
	// The app may have moved into an organization since the rule was made.
	allowed, err := store.AgentTraceAlertAllowed(ctx, rule.AppID)
	if err == nil && !allowed {
		return state.AgentTraceObservation{}, false
	}
	var seen state.AgentTraceObservation
	if err == nil {
		now := e.now()
		seen, err = store.ObserveAgentTraces(ctx, rule.Metric, state.AgentTraceWindow{AccountID: rule.AccountID, AppID: rule.AppID, AgentName: rule.AgentName,
			ScoreName: rule.AgentScoreName, Since: e.windowStart(rule.WindowSpec, now), Until: now, Limit: limit})
	}
	if err != nil {
		e.log.Warn("alerts: read outside agent traces", "rule", rule.ID, "metric", rule.Metric, "err", err)
		return state.AgentTraceObservation{}, false
	}
	return seen, true
}

// agentTraceNotes names the traces a firing rule is about.
func (e *Evaluator) agentTraceNotes(ctx context.Context, rule state.AlertRule) []string {
	seen, _ := e.agentTraces(ctx, rule, api.AlertFailureNotes)
	var notes []string
	for _, t := range seen.Named {
		notes = append(notes, routeAlertNote(agentTraceNote(rule.Metric, t)))
	}
	return notes
}

func agentTraceNote(metric state.AlertMetric, t state.ObservedAgentTrace) string {
	who := "Trace " + t.TraceID
	if t.AgentName != "" {
		who = fmt.Sprintf("Agent %s trace %s", t.AgentName, t.TraceID)
	}
	switch metric {
	case state.AlertMetricAgentTraceLoops:
		what := "the same call to " + t.Tool
		if t.Calls > 1 {
			what = fmt.Sprintf("the same %d tool calls, the last one to %s,", t.Calls, t.Tool)
		}
		return fmt.Sprintf("%s made %s %d times in a row", who, what, t.Repeats)
	case state.AlertMetricAgentTraceCost:
		return fmt.Sprintf("%s cost about $%s at list price", who, agentharness.FormatUSD(estimate.Millicents(t.CostMicros)))
	case state.AlertMetricAgentTraceScore:
		return fmt.Sprintf("%s scored %.2f", who, t.Value)
	}
	return fmt.Sprintf("%s failed %s with %d failed step(s)", who, t.At.Format(failureNoteTime), t.Errors)
}
