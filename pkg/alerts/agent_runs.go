package alerts

// ADR-20261225110748 step 1: agent_run_failures counts the hosted agent runs
// that failed, and agent_missed_runs fires when an agent's schedule stops
// succeeding, whatever the cause: failing runs, no live release, maintenance,
// or times skipped for overlap or quota.

import (
	"context"
	"errors"
	"fmt"
	"slices"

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

// observeAgentAlert evaluates both hosted agent metrics. A store without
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
	n, err := store.CountAgentRunFailures(ctx, rule.AccountID, rule.AppID, rule.AgentName, e.windowStart(rule.WindowSpec, now), now)
	if err != nil {
		e.log.Warn("alerts: count agent run failures", "rule", rule.ID, "err", err)
		return 0, false, skipDegraded
	}
	return float64(n), compareFloat(float64(n), rule.Comparison, rule.Threshold), ""
}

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
	runs, err := store.ListAgentRunFailures(ctx, rule.AccountID, rule.AppID, rule.AgentName, e.windowStart(rule.WindowSpec, now), now, api.AlertFailureNotes)
	if err != nil {
		e.log.Warn("alerts: read agent run failure notes", "rule", rule.ID, "err", err)
		return nil
	}
	for _, r := range runs {
		notes = append(notes, routeAlertNote(failedAgentRunNote(r)))
	}
	return notes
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
