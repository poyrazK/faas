package alerts

// ADR-20261225110748 step 1: agent_run_failures counts the hosted agent runs
// that failed, and agent_missed_runs fires when an agent's schedule stops
// succeeding, whatever the cause: failing runs, no live release, maintenance,
// or times skipped for overlap or quota. ADR-20261222121500 amendment 5:
// agent_run_loops counts the runs that kept repeating the same tool calls, and
// agent_run_spend_usd is what runs spent on models. Amendment 8:
// agent_run_score_avg is the average score of the scored runs.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// lateAgentSchedule is one watched schedule and its times without a
// successful run.
type lateAgentSchedule struct {
	schedule state.AgentSchedule
	missed   int
}

// observeAgentAlert evaluates the hosted agent metrics. A store without
// hosted agents, a rule outside production or an agent filter that names no
// watchable agent degrades the rule.
func (e *Evaluator) observeAgentAlert(ctx context.Context, rule state.AlertRule) (float64, bool, string) {
	if rule.Metric == state.AlertMetricAgentMissedRuns {
		late, ok := e.lateAgentSchedules(ctx, rule)
		if !ok {
			return 0, false, skipDegraded
		}
		worst := 0.0
		if len(late) > 0 {
			worst = float64(late[0].missed)
		}
		return worst, compareFloat(worst, rule.Comparison, rule.Threshold), ""
	}
	store, ok := e.agentAlertStore(ctx, rule)
	if !ok {
		return 0, false, skipDegraded
	}
	now := e.now()
	value, err := agentAlertValue(ctx, store, rule, e.windowStart(rule.WindowSpec, now), now)
	if errors.Is(err, errFewScoredRuns) {
		return value, false, skipInsufficient
	}
	if err != nil {
		e.log.Warn("alerts: read agent runs", "rule", rule.ID, "metric", rule.Metric, "err", err)
		return 0, false, skipDegraded
	}
	return value, compareFloat(value, rule.Comparison, rule.Threshold), ""
}

// errFewScoredRuns is an average of too few runs to say anything.
var errFewScoredRuns = errors.New("too few scored agent runs")

// agentAlertValue reads a windowed agent metric.
func agentAlertValue(ctx context.Context, store state.AgentAlertStore, rule state.AlertRule, since, now time.Time) (float64, error) {
	switch rule.Metric {
	case state.AlertMetricAgentRunLoops:
		n, err := store.CountAgentRunLoops(ctx, rule.AccountID, rule.AppID, rule.AgentName, since, now)
		return float64(n), err
	case state.AlertMetricAgentRunSpend:
		spend, err := store.AgentRunSpend(ctx, rule.AccountID, rule.AppID, rule.AgentName, since, now, 1)
		return float64(spend.Millicents) / millicentsPerDollar, err
	case state.AlertMetricAgentRunScore:
		scores, err := store.AgentRunScoreAverage(ctx, rule.AccountID, rule.AppID, rule.AgentName, rule.AgentScoreName, since, now, 1)
		if err == nil && scores.Runs < api.AgentRunScoreAlertRunsMin {
			err = errFewScoredRuns
		}
		return scores.Average, err
	}
	n, err := store.CountAgentRunFailures(ctx, rule.AccountID, rule.AppID, rule.AgentName, since, now)
	return float64(n), err
}

const millicentsPerDollar = 100_000

// agentAlertStore returns the store an agent rule reads, unless the rule
// cannot be evaluated.
func (e *Evaluator) agentAlertStore(ctx context.Context, rule state.AlertRule) (state.AgentAlertStore, bool) {
	store, ok := optional.As[state.AgentAlertStore](e.store)
	if !ok || rule.AppID == "" || rule.EnvironmentID != "" {
		return nil, false
	}
	if rule.AgentName == "" {
		return store, true
	}
	// A read error leaves the rule running, as for job and cron filters.
	declared, err := store.AlertAgentTarget(ctx, rule.AccountID, rule.AppID, rule.AgentName)
	if errors.Is(err, state.ErrNotFound) || err == nil && !declared && rule.Metric == state.AlertMetricAgentMissedRuns {
		e.log.Info("alerts: filtered rule's agent is gone", "rule", rule.ID, "agent", rule.AgentName)
		return nil, false
	}
	return store, true
}

// lateAgentSchedules lists the schedules the rule watches, most missed times
// first. ok is false when the rule cannot be evaluated.
func (e *Evaluator) lateAgentSchedules(ctx context.Context, rule state.AlertRule) ([]lateAgentSchedule, bool) {
	store, ok := e.agentAlertStore(ctx, rule)
	if !ok {
		return nil, false
	}
	filter := state.AgentScheduleFilter{AppID: rule.AppID, AgentName: rule.AgentName, Limit: api.AgentScheduleCheckPage}
	now := e.now()
	var late []lateAgentSchedule
	for {
		page, err := store.ListAgentSchedules(ctx, filter)
		if err != nil {
			e.log.Warn("alerts: list agent schedules", "rule", rule.ID, "err", err)
			return nil, false
		}
		for _, schedule := range page {
			missed, err := schedule.Missed(now)
			if err != nil {
				e.log.Warn("alerts: agent schedule", "rule", rule.ID, "workflow", schedule.WorkflowName, "err", err)
				continue
			}
			late = append(late, lateAgentSchedule{schedule: schedule, missed: missed})
		}
		if len(page) < filter.Limit {
			break
		}
		filter.AfterAgentID, filter.AfterWorkflowName = page[len(page)-1].AgentID, page[len(page)-1].WorkflowName
	}
	slices.SortStableFunc(late, func(a, b lateAgentSchedule) int { return b.missed - a.missed })
	return late, true
}

// agentNotes names what a firing agent rule counted: the newest failed runs,
// or the schedules that missed times, worst first.
func (e *Evaluator) agentNotes(ctx context.Context, rule state.AlertRule) []string {
	var notes []string
	if rule.Metric == state.AlertMetricAgentMissedRuns {
		late, _ := e.lateAgentSchedules(ctx, rule)
		for _, l := range late {
			if l.missed == 0 || len(notes) == api.AlertFailureNotes {
				break
			}
			notes = append(notes, routeAlertNote(lateAgentScheduleNote(l)))
		}
		return notes
	}
	store, ok := e.agentAlertStore(ctx, rule)
	if !ok {
		return nil
	}
	now := e.now()
	notes, err := agentRunNotes(ctx, store, rule, e.windowStart(rule.WindowSpec, now), now)
	if err != nil {
		e.log.Warn("alerts: read agent run notes", "rule", rule.ID, "metric", rule.Metric, "err", err)
		return nil
	}
	for i := range notes {
		notes[i] = routeAlertNote(notes[i])
	}
	return notes
}

// agentRunNotes names the runs a windowed agent metric counted.
func agentRunNotes(ctx context.Context, store state.AgentAlertStore, rule state.AlertRule, since, now time.Time) (notes []string, err error) {
	switch rule.Metric {
	case state.AlertMetricAgentRunLoops:
		loops, err := store.ListAgentRunLoops(ctx, rule.AccountID, rule.AppID, rule.AgentName, since, now, api.AlertFailureNotes)
		for _, l := range loops {
			notes = append(notes, loopingAgentRunNote(l))
		}
		return notes, err
	case state.AlertMetricAgentRunSpend:
		spend, err := store.AgentRunSpend(ctx, rule.AccountID, rule.AppID, rule.AgentName, since, now, api.AlertFailureNotes)
		for _, r := range spend.Runs {
			notes = append(notes, fmt.Sprintf("Agent %s run %s spent $%s on models (trigger %s)", r.AgentName, r.RunID, agentharness.FormatUSD(r.Millicents), r.Trigger))
		}
		return notes, err
	case state.AlertMetricAgentRunScore:
		scores, err := store.AgentRunScoreAverage(ctx, rule.AccountID, rule.AppID, rule.AgentName, rule.AgentScoreName, since, now, api.AlertFailureNotes)
		for _, r := range scores.Lowest {
			notes = append(notes, fmt.Sprintf("Agent %s run %s scored %.2f", r.AgentName, r.RunID, r.Value))
		}
		return notes, err
	}
	runs, err := store.ListAgentRunFailures(ctx, rule.AccountID, rule.AppID, rule.AgentName, since, now, api.AlertFailureNotes)
	for _, r := range runs {
		notes = append(notes, failedAgentRunNote(r))
	}
	return notes, err
}

// loopingAgentRunNote names one loop: the agent, the run, what it repeated and
// whether its version stopped it.
func loopingAgentRunNote(l state.LoopingAgentRun) string {
	what := "the same call to " + l.Tool
	if l.Calls > 1 {
		what = fmt.Sprintf("the same %d tool calls, the last one to %s,", l.Calls, l.Tool)
	}
	note := fmt.Sprintf("Agent %s run %s made %s %d times in a row %s", l.AgentName, l.RunID, what, l.Repeats, l.At.Format(failureNoteTime))
	if l.Stopped {
		return note + " and was stopped by its loop_limit"
	}
	return note
}

var agentRunFailureVerbs = map[string]string{"timed_out": "timed out", "out_of_memory": "ran out of memory"}

// failedAgentRunNote names one failed run: the agent, the run, how it ended,
// what started it and its error.
func failedAgentRunNote(r state.FailedAgentRun) string {
	verb := agentRunFailureVerbs[r.State]
	if verb == "" {
		verb = "failed"
	}
	note := fmt.Sprintf("Agent %s run %s %s %s (trigger %s)", r.AgentName, r.ID, verb, r.FinishedAt.Format(failureNoteTime), r.Trigger)
	detail := r.OutcomeCode
	if r.OutcomeMessage != "" {
		if detail != "" {
			detail += ": "
		}
		detail += r.OutcomeMessage
	}
	if detail != "" {
		note += " — " + failureErrorText(detail)
	}
	return note
}

// lateAgentScheduleNote describes one late schedule: the agent, how many
// times it missed, its last success and why, when something says so.
func lateAgentScheduleNote(l lateAgentSchedule) string {
	s := l.schedule
	count, times := fmt.Sprint(l.missed), "times"
	switch {
	case l.missed >= api.CronMissedRunsMax:
		count += "+"
	case l.missed == 1:
		times = "time"
	}
	tz := s.Timezone
	if tz == "" {
		tz = "UTC"
	}
	note := fmt.Sprintf("Agent %s (%s %s) missed %s scheduled %s; ", s.AgentName, s.Schedule, tz, count, times)
	if s.SucceededAt.IsZero() {
		note += "no successful run on record"
	} else {
		note += "last success " + s.SucceededAt.UTC().Format(failureNoteTime)
	}
	if reason := s.MissedReason(); reason != "" {
		return note + "; " + reason
	}
	if s.LastRunFailed() {
		note += "; its last run failed"
		if s.FailedRunID != "" {
			note += " (agent run " + s.FailedRunID + ", " + s.FailedCode + ")"
		} else {
			note += " (workflow run " + s.EndedWorkflowRunID + ")"
		}
	}
	return note
}
