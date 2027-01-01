package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// agentSchedulePass is the keyset position of the agent schedule pass. A
// pass that spans minutes finishes before it restarts, as the others do.
type agentSchedulePass struct {
	minute           int64
	after            string
	complete, failed bool
	// kept is the minute that last looked after the other cursors.
	kept int64
}

// runAgentSchedulesTick admits the due schedules of released agents
// (ADR-20261223120000 §4). It is a pass of its own because agent triggers run
// on the release that serves, not on the newest deployment.
func (l *Loop) runAgentSchedulesTick(ctx context.Context) error {
	store, ok := optional.As[state.AgentTriggerStore](l.engine.Store())
	if !ok {
		return nil
	}
	now := l.now()
	pass := &l.agentSchedules
	if minute := now.Unix() / 60; minute != pass.minute {
		pass.minute = minute
		if pass.complete {
			pass.after, pass.failed = "", false
		}
		pass.complete = false
	}
	if pass.complete {
		return nil
	}
	candidates, err := store.ListAgentTriggerScheduleCandidates(ctx, l.engine.OwnerNodeID(), pass.after, workflowScheduleBatch)
	if err != nil {
		return err
	}
	var failures []error
	for _, candidate := range candidates {
		if l.engine.capabilities != nil && !l.engine.capabilities.EveryAccount("workflows") && !l.workflowCapabilityAllowed(ctx, candidate.AppID) {
			continue
		}
		failures = append(failures, l.admitAgentSchedules(ctx, store, candidate)...)
	}
	pass.failed = pass.failed || len(failures) > 0
	if len(candidates) < workflowScheduleBatch {
		pass.complete = !pass.failed
		pass.after, pass.failed = "", false
		// Whatever failed: one app that can never be admitted must not keep
		// this from every other app.
		if pass.kept != pass.minute {
			pass.kept = pass.minute
			failures = append(failures, l.keepAgentScheduleCursors(ctx))
		}
	} else {
		pass.after = candidates[len(candidates)-1].AppID
	}
	return errors.Join(failures...)
}

// keepAgentScheduleCursors looks after the schedules a pass does not visit
// (ADR-20261225110748). It forgets those live releases no longer declare:
// admission forgets them too, but only for an app that still has an agent
// schedule. And it moves the start of a blocked account's schedules along, so
// the times it could not run do not count as missed when it comes back.
func (l *Loop) keepAgentScheduleCursors(ctx context.Context) error {
	keeper, ok := optional.As[state.AgentScheduleCursorKeeper](l.engine.Store())
	if !ok {
		return nil
	}
	now := l.now()
	_, pruneErr := keeper.PruneRetiredAgentScheduleCursors(ctx, now.Add(-api.AgentScheduleCursorIdle))
	_, holdErr := keeper.HoldBlockedAgentScheduleCursors(ctx, now)
	return errors.Join(pruneErr, holdErr)
}

func (l *Loop) admitAgentSchedules(ctx context.Context, store state.AgentTriggerStore, candidate state.WorkflowScheduleCandidate) []error {
	var definitions []api.WorkflowSpec
	if err := json.Unmarshal(candidate.Workflows, &definitions); err != nil {
		return []error{fmt.Errorf("agent schedules: decode app %s: %w", candidate.AppID, err)}
	}
	var failures []error
	for _, definition := range definitions {
		if definition.Trigger == nil || definition.Trigger.Type != "schedule" {
			continue
		}
		cursor, changed, err := store.AdmitAgentTriggerSchedule(ctx, candidate.AppID, candidate.DeploymentID, definition.Name, l.now())
		if err != nil {
			failures = append(failures, fmt.Errorf("agent schedules: admit %s/%s: %w", candidate.AppID, definition.Name, err))
			continue
		}
		if changed && l.log != nil {
			l.log.Info("agent schedule evaluated", "app_id", candidate.AppID, "workflow", definition.Name,
				"agent", api.AgentTriggerAgent(definition.Name), "status", cursor.Status, "run_id", cursor.LastRunID, "scheduled_for", cursor.ScheduledFor)
		}
	}
	return failures
}
