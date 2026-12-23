package main

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const maxWorkspaceServiceWaiters = 4

func (s *sandboxServer) runWorkspaceBatch(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	var ms int64
	if req.Apply != nil {
		ms = req.Apply.WaitServicesMillis
	} else {
		ms = req.Undo.WaitServicesMillis
	}
	c := s.commands
	if ms > 0 {
		// A request rejected for capacity must never have written any files.
		n := c.editWaits.Add(1)
		defer c.editWaits.Add(-1)
		if n > maxWorkspaceServiceWaiters {
			return nil, sandboxError(sandboxproto.CodeLimit, "the session already has %d workspace service waits", maxWorkspaceServiceWaiters)
		}
	}
	var recovery *workspaceRecovery
	if req.Apply != nil && req.Apply.RollbackOnFailure {
		recovery = &workspaceRecovery{done: make(chan struct{})}
	}
	out, err := s.commitWorkspaceBatch(ctx, req, call, recovery)
	if err != nil || ms == 0 || out.State != "applied" {
		return out, err
	}
	if recovery != nil {
		if out.Replayed {
			return out, nil
		}
		// Publication commits the requested policy. Disconnecting after
		// that point must not abandon a broken deployment or start it twice.
		defer close(recovery.done)
		recovery.result, recovery.err = s.verifyAndRecoverWorkspace(ctx, req.WorkspaceSession, out, ms)
		return recovery.result, recovery.err
	}
	// All files are closed and workspaceWrites is released. Only decorate
	// this copy, so replay with a different timeout can observe fresh state.
	out.ServiceVerification, err = c.waitWorkspaceServices(ctx, call.Inbound(), out.ServiceRestarts, ms)
	return out, err
}

// Read status and subscribe under the command lock. The event log only
// provides notifications. Its ring may wrap without losing restart identity.
func (c *sandboxCommands) waitWorkspaceServices(ctx context.Context, inbound <-chan sandboxproto.Frame, notices []api.SandboxEditRestartNotice, ms int64) (*api.SandboxServiceVerification, error) {
	result := &api.SandboxServiceVerification{Items: make([]api.SandboxServiceVerificationItem, len(notices))}
	timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
	defer timer.Stop()
	expired := false
	c.mu.Lock()
	events := c.events
	for {
		if c.restartsClosed || events != c.events {
			c.mu.Unlock()
			return nil, context.Canceled
		}
		for i, n := range notices {
			result.Items[i] = c.verifyEditLocked(n)
		}
		result.Outcome = result.SettledOutcome()
		if result.Outcome != "" || expired {
			c.mu.Unlock()
			if result.Outcome == "" {
				result.Outcome = "timeout"
			}
			return result, nil
		}
		changed := events.subscribeLocked()
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-inbound:
			return nil, context.Canceled
		case <-timer.C:
			expired = true
		case <-changed:
		}
		c.mu.Lock()
	}
}

func (c *sandboxCommands) verifyEditLocked(n api.SandboxEditRestartNotice) api.SandboxServiceVerificationItem {
	item := api.SandboxServiceVerificationItem{Name: n.Name, RestartID: n.RestartID, State: "unavailable"}
	if n.State == "blocked" {
		item.State, item.Reason = n.State, n.Reason
		return item
	}
	v := c.services[n.Name]
	if v == nil || n.RestartID == "" {
		return item
	}
	view := v.snapshotLocked(c)
	for _, h := range view.EditRestartHistory {
		if h.RestartID != n.RestartID {
			continue
		}
		item.State, item.Reason, item.Replacement = h.State, h.Reason, h.Replacement
		// Never report a healthy replacement if its run has since ended,
		// or silently follow a different generation on a keyed retry.
		if h.State == "ready" || h.State == "running" {
			switch {
			case view.Handle != h.Replacement || view.State == "stopping":
				item.State = "superseded"
			case view.ExitCode != nil:
				item.State, item.Reason = "failed", "exited"
			}
		}
		break
	}
	return item
}
