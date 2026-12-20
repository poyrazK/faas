package main

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// One owner decides whether to roll back. Closing done publishes both
// results to keyed retries without holding workspaceWrites while waiting.
type workspaceRecovery struct {
	done   chan struct{}
	result api.SandboxWorkspaceApplyResult
	err    error
}

func (r *workspaceRecovery) pending() bool {
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

func (s *sandboxServer) verifyAndRecoverWorkspace(ctx context.Context, session string, out api.SandboxWorkspaceApplyResult, ms int64) (api.SandboxWorkspaceApplyResult, error) {
	deadline := time.Now().Add(time.Duration(ms) * time.Millisecond)
	c := s.commands
	verification, err := c.waitWorkspaceServices(ctx, nil, out.ServiceRestarts, ms)
	if err != nil {
		return out, err
	}
	out.ServiceVerification = verification
	r := &api.SandboxServiceRollback{}
	out.ServiceRollback = r
	switch {
	case verification.Outcome == "timeout":
		r.State, r.Reason = "skipped", "wait_timeout"
	case verification.Outcome != "failed":
		r.State = "not_needed"
	case !verification.StartupFailed():
		r.State, r.Reason = "skipped", "unconfirmed"
	default:
		// Do not enter the apply policy again. Reuse guarded undo exactly
		// once, then spend only the remaining time checking the restored run.
		s.restoreFailedWorkspace(ctx, session, out, deadline)
		if r.State == "restored" {
			remaining := max(0, time.Until(deadline).Milliseconds())
			r.ServiceVerification, err = c.waitWorkspaceServices(ctx, nil, r.ServiceRestarts, remaining)
		}
	}
	return out, err
}

func (s *sandboxServer) restoreFailedWorkspace(ctx context.Context, session string, out api.SandboxWorkspaceApplyResult, deadline time.Time) {
	r := out.ServiceRollback
	r.State = "skipped"
	if !s.workspaceWrites.TryLock() {
		r.Reason = "workspace_busy"
		return
	}
	defer s.workspaceWrites.Unlock()
	base, err := s.workspaceBaselineFor(session, out.BaselineID)
	if err != nil {
		r.Reason = "baseline_changed"
		return
	}
	b := newWorkspaceBatch(len(out.Items))
	defer b.close()
	b.base = base
	stage, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	undo := api.SandboxWorkspaceUndoRequest{Receipt: immutableWorkspaceReceipt(out)}
	if err := b.prepareUndo(stage, &sandboxproto.Call{}, s, undo); err != nil {
		r.Reason = "deadline"
		return
	}
	if b.out.State == "prepared" {
		// Lock order matches ordinary publication. Do all staging before
		// taking the command lock so only the final rechecks and renames
		// need to exclude concurrent manual service changes.
		c := s.commands
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.canRecoverWorkspaceLocked(out) {
			r.Reason = "service_changed"
			return
		}
		if stage.Err() != nil || !time.Now().Before(deadline) {
			r.Reason = "deadline"
			return
		}
		b.publish()
	}
	if b.out.State != "applied" {
		r.State = b.out.State
		for i, item := range b.out.Items {
			if item.Reason != "" {
				r.Failures = append(r.Failures, api.SandboxRollbackFailure{Index: i, Reason: item.Reason})
			}
		}
		return
	}
	b.recordWorkspaceChange()
	r.State = "restored"
	for _, n := range out.ServiceRestarts {
		if n.State == "blocked" {
			continue
		}
		v := s.commands.services[n.Name]
		// Take over any pending exit retry rather than scheduling a second
		// launch. queueServiceEditLocked applies the same budget and lifetime.
		if v.view.State == "restarting" {
			v.cancelRestartLocked()
		}
		r.ServiceRestarts = append(r.ServiceRestarts, s.queueServiceEditLocked(v, "undo", v.matchingEditPaths(b.out.Items), v.view.ExitCode != nil)) //nolint:contextcheck // Health checks and restarts outlive the request; they stop with the service, not the call.
	}
}

// The triggering generation must still belong solely to this batch.
// Never revive an explicitly stopped service, replace a newer generation,
// or bypass the supervisor's OOM and lifetime rules.
func (c *sandboxCommands) canRecoverWorkspaceLocked(out api.SandboxWorkspaceApplyResult) bool {
	if c.restartsClosed {
		return false
	}
	for i, n := range out.ServiceRestarts {
		if n.State == "blocked" {
			continue
		}
		v := c.services[n.Name]
		if v == nil || v.changing || v.edit != nil || v.invalidRollbackID == n.RestartID || c.stack.shuttingDown(n.Name) {
			return false
		}
		view := v.snapshotLocked(c)
		history := view.EditRestartHistory
		if len(history) == 0 || c.byID[view.Handle] == nil {
			return false
		}
		last := history[len(history)-1]
		if last.RestartID != n.RestartID || last.Operation != "apply" {
			return false
		}
		item := out.ServiceVerification.Items[i]
		if item.Replacement != "" && item.Replacement != view.Handle {
			return false
		}
		switch item.State {
		case "ready", "running", "unready":
			if view.State != item.State {
				return false
			}
		case "failed":
			switch item.Reason {
			case "start_failed":
				if view.Handle != last.Handle || view.RestartBlockedReason != "start_failed" {
					return false
				}
			case "exited":
				if (view.State != "failed" && view.State != "exited" && view.State != "restarting") ||
					view.TimedOut || view.TerminationReason == "canceled" || view.RestartBlockedReason == "oom_killed" {
					return false
				}
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}
