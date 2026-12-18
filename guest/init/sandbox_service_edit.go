package main

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// Each pending timer belongs to one service generation. Its callback takes
// the command lock before inspecting the timer or the service definition.
type serviceEditTimer struct {
	handle string
	timer  *time.Timer
	// Only guarded recovery may relaunch the generation that failed to start.
	revive bool
}

// Called once after a complete publication, before storing the write
// receipt. Never wait for a stop, launch or probe under workspaceWrites.
func (s *sandboxServer) scheduleServiceEdits(op string, items []api.SandboxWorkspaceApplyItem) []api.SandboxEditRestartNotice {
	c := s.commands
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.restartsClosed {
		return nil
	}
	var notices []api.SandboxEditRestartNotice
	for _, name := range slices.Sorted(maps.Keys(c.services)) {
		v := c.services[name]
		if len(v.spec.RestartOnEdit) == 0 || v.changing || c.stack.shuttingDown(name) {
			continue
		}
		matched := v.matchingEditPaths(items)
		if len(matched) == 0 || !v.editableRunLocked(c) {
			continue
		}
		notices = append(notices, s.queueServiceEditLocked(v, op, matched, false))
	}
	return notices
}

func (v *namedService) matchingEditPaths(items []api.SandboxWorkspaceApplyItem) []string {
	var matched []string
	for _, item := range items {
		if api.SandboxEditPathMatches(v.spec.RestartOnEdit, item.Path) {
			matched = append(matched, item.Path)
		}
		if item.To != "" && api.SandboxEditPathMatches(v.spec.RestartOnEdit, item.To) {
			matched = append(matched, item.To)
		}
	}
	return matched
}

func (s *sandboxServer) queueServiceEditLocked(v *namedService, op string, matched []string, revive bool) api.SandboxEditRestartNotice {
	c := s.commands
	n := api.SandboxEditRestartNotice{Name: v.view.Name}
	if v.edit != nil {
		h := v.latestEditLocked()
		v.invalidRollbackID = h.RestartID
		if h.Operation != op {
			h.Operation = "mixed"
		}
		addEditPaths(h, matched)
		n.State, n.RestartID = "coalesced", h.RestartID
	} else {
		now := c.now()
		next, reason := v.nextRestartLocked(now)
		n.RestartID = uuid.NewString()
		h := api.SandboxServiceEditRestart{RestartID: n.RestartID, Operation: op, Handle: v.view.Handle, AtUnix: now.UnixMilli()}
		addEditPaths(&h, matched)
		if reason != "" {
			h.State, h.Reason = "blocked", reason
			c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRestartBlocked, Reason: reason})
		} else {
			h.State, h.ScheduledAtUnix = "scheduled", next.UnixMilli()
			task := &serviceEditTimer{handle: h.Handle, revive: revive}
			v.edit = task
			task.timer = time.AfterFunc(next.Sub(now), func() { s.restartEditedService(v, task) })
		}
		history := v.view.EditRestartHistory
		if len(history) == api.SandboxEditHistoryLimit {
			history = history[1:]
		}
		v.view.EditRestartHistory = append(slices.Clone(history), h)
		n.State, n.Reason = h.State, h.Reason
	}
	return n
}

func (v *namedService) editableRunLocked(c *sandboxCommands) bool {
	switch v.snapshotLocked(c).State {
	case "running", "starting", "ready", "unready":
		return c.byID[v.view.Handle] != nil
	}
	return false
}

// Receipts can be encoded after releasing c.mu. Copy the slice and any
// paths before modifying a previously returned status.
func (v *namedService) latestEditLocked() *api.SandboxServiceEditRestart {
	h := slices.Clone(v.view.EditRestartHistory)
	v.view.EditRestartHistory = h
	return &h[len(h)-1]
}

func addEditPaths(h *api.SandboxServiceEditRestart, paths []string) {
	h.Paths = slices.Clone(h.Paths)
	for _, p := range paths {
		if slices.Contains(h.Paths, p) {
			continue
		}
		if len(h.Paths) >= api.SandboxEditHistoryPaths {
			h.Truncated = true
			break
		}
		next := append(h.Paths, p)
		if raw, _ := json.Marshal(next); len(raw) > api.SandboxEditHistoryPathBytes {
			h.Truncated = true
			continue
		}
		h.Paths = next
	}
}

func editReplacing(previous api.SandboxService) bool {
	h := previous.EditRestartHistory
	return len(h) > 0 && h[len(h)-1].State == "stopping" && h[len(h)-1].Handle == previous.Handle
}

func (v *namedService) finishEditProbeLocked(handle, state string) {
	for i, h := range v.view.EditRestartHistory {
		if h.State != "starting" || h.Replacement != handle {
			continue
		}
		h.State = state
		if state == "failed" {
			h.Reason = "exited"
		} else if state == "unready" {
			h.Reason = "probe_failed"
			if r := v.view.Readiness; r != nil && r.Reason == "timeout" {
				h.Reason = "timeout"
			}
		}
		v.view.EditRestartHistory = slices.Clone(v.view.EditRestartHistory)
		v.view.EditRestartHistory[i] = h
		return
	}
}

func (v *namedService) cancelEditLocked(c *sandboxCommands) {
	if v.edit == nil {
		return
	}
	v.edit.timer.Stop()
	v.edit = nil
	v.latestEditLocked().State = "canceled"
	c.events.wakeLocked()
}

func (v *namedService) editFailureLocked(c *sandboxCommands, state, reason string) {
	h := v.latestEditLocked()
	h.State, h.Reason = state, reason
	c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRestartBlocked, Reason: reason})
}

func (s *sandboxServer) restartEditedService(v *namedService, task *serviceEditTimer) {
	c := s.commands
	c.mu.Lock()
	defer c.mu.Unlock()
	if v.edit != task {
		return
	}
	// Some terminal transitions (for example a refused probe) have no
	// corresponding public event. Wake verification readers in those cases too.
	defer c.events.wakeLocked()
	name := v.view.Name
	if c.restartsClosed || c.stack.shuttingDown(name) || c.services[name] != v || v.view.Handle != task.handle || v.changing || (!task.revive && !v.editableRunLocked(c)) {
		v.cancelEditLocked(c)
		return
	}
	v.edit = nil
	if reason := v.restartBlockedLocked(c.now()); reason != "" {
		v.editFailureLocked(c, "blocked", reason)
		return
	}
	// Keep the old process running throughout the cooldown. Own the stop
	// under the same guard as a manual change so the exit watcher cannot
	// schedule a second replacement.
	cmd := c.byID[task.handle]
	if cmd == nil {
		// A retained terminal command can be evicted during backoff.
		v.editFailureLocked(c, "failed", "capacity")
		return
	}
	previous := v.view.State
	v.stopHealthLocked()
	v.changing = true
	if v.view.ExitCode == nil {
		v.view.State = "stopping"
	}
	v.latestEditLocked().State = "stopping"
	c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRestarting, Attempt: v.view.RestartCount + 1})
	c.mu.Unlock()
	err := stopServiceCommand(cmd)
	c.mu.Lock()
	v.snapshotLocked(c)
	v.changing = false
	defer c.stack.notifyLocked()
	if err != nil {
		if v.view.ExitCode == nil {
			v.view.State = previous
			s.startHealthLocked(v, cmd)
		}
		v.editFailureLocked(c, "failed", "stop_failed")
		return
	}
	if c.restartsClosed || c.stack.shuttingDown(name) || c.services[name] != v || v.view.Handle != task.handle {
		v.latestEditLocked().State = "canceled"
		return
	}
	if cmd.proc.remainingGroup() {
		v.editFailureLocked(c, "failed", "previous_group_running")
		return
	}
	_, err = s.launchServiceLocked(context.Background(), v, &sandboxproto.Call{}, true)
	// Once launched, the replacement owns its readiness outcome.
	if v.view.Handle != task.handle {
		return
	}
	if err == nil {
		// launchServiceLocked rejected an expired lifetime after the stop.
		h := v.latestEditLocked()
		h.State, h.Reason = "blocked", "timeout"
		return
	}
	reason := restartLaunchFailure(err)
	v.blockRestartLocked(c, reason)
	h := v.latestEditLocked()
	h.State, h.Reason = "failed", reason
}
