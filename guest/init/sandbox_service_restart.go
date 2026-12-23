package main

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// A manual launch gets a fresh deadline and budget. Automatic replacements
// share the original deadline, including time spent waiting for a restart.
func (v *namedService) recordLaunchLocked(previous api.SandboxService, started time.Time, automatic bool) {
	v.next = time.Time{}
	v.view.RestartCount = previous.RestartCount
	if automatic {
		v.restarts = append(v.restarts, started)
		v.view.RestartCount++
	} else {
		v.restarts = nil
		v.deadline = started.Add(time.Duration(v.spec.TimeoutMillis) * time.Millisecond)
	}
	if previous.ExitCode == nil {
		return
	}
	// Returned status values can still be marshaled after the lock is
	// released. Never mutate a history slice already handed to a caller.
	history := previous.RestartHistory
	if len(history) == api.SandboxServiceHistoryLimit {
		history = history[1:]
	}
	v.view.RestartHistory = append(slices.Clone(history), api.SandboxServiceRun{
		Handle: previous.Handle, StartedAtUnix: previous.StartedAtUnix, ExitCode: *previous.ExitCode,
		Signal: previous.Signal, TerminationReason: previous.TerminationReason, Automatic: automatic,
		RestartedUnhealthy: automatic && v.healthRestart,
		RestartedOnEdit:    automatic && editReplacing(previous),
	})
}

// Called once when the leader's final status is first recorded. The plan
// is visible immediately, even if the output pipes are still draining.
func (v *namedService) planRestartLocked(now time.Time) {
	p := v.spec.RestartPolicy
	if p == nil || p.Mode == "on_edit" || (v.view.TerminationReason == "canceled" && !v.healthRestart) {
		return
	}
	if v.view.TimedOut {
		v.view.RestartBlockedReason = "timeout"
		return
	}
	if v.view.TerminationReason == "oom_killed" && !p.RestartOnOOM {
		v.view.RestartBlockedReason = "oom_killed"
		return
	}
	if p.Mode == "on_failure" && *v.view.ExitCode == 0 && !v.healthRestart {
		return
	}
	next, blocked := v.nextRestartLocked(now)
	if blocked != "" {
		v.view.RestartBlockedReason = blocked
		return
	}
	v.view.State = "restarting"
	v.next = next
	v.view.NextRestartAtUnix = next.UnixMilli()
}

// Exit, health and edit restarts share one rolling window and deadline.
func (v *namedService) nextRestartLocked(now time.Time) (time.Time, string) {
	if blocked := v.restartBlockedLocked(now); blocked != "" {
		return time.Time{}, blocked
	}
	p := v.spec.RestartPolicy
	delay := min(p.BackoffMillis<<len(v.restarts), p.MaxBackoffMillis)
	next := now.Add(time.Duration(delay) * time.Millisecond)
	if !next.Before(v.deadline) {
		return time.Time{}, "timeout"
	}
	return next, ""
}

// Recheck a delayed edit before signaling a live service. The cooldown
// has already elapsed, so only the budget and original deadline apply.
func (v *namedService) restartBlockedLocked(now time.Time) string {
	p := v.spec.RestartPolicy
	cutoff := now.Add(-time.Duration(p.WindowMillis) * time.Millisecond)
	for len(v.restarts) > 0 && !v.restarts[0].After(cutoff) {
		v.restarts = v.restarts[1:]
	}
	if len(v.restarts) >= p.MaxRestarts {
		return "budget_exhausted"
	}
	if v.deadline.Sub(now) < time.Millisecond {
		return "timeout"
	}
	return ""
}

func (v *namedService) cancelRestartLocked() {
	if v.timer != nil {
		v.timer.Stop()
		v.timer = nil
	}
	v.next = time.Time{}
	v.view.NextRestartAtUnix = 0
	v.view.State = "stopped"
}

func (v *namedService) blockRestartLocked(c *sandboxCommands, reason string) {
	v.cancelRestartLocked()
	v.view.State = "failed"
	v.view.RestartBlockedReason = reason
	c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRestartBlocked, Reason: reason})
}

// Only opted-in services wait for the completion notification. No polling
// or activity from the original HTTP client is required.
func (s *sandboxServer) watchServiceExit(v *namedService, cmd *backgroundCommand) {
	c := s.commands
	handle := cmd.handle
	if v.spec.HealthCheck != nil {
		<-cmd.exited
		c.mu.Lock()
		if v.view.Handle == handle {
			v.stopHealthLocked()
		}
		c.mu.Unlock()
		if v.spec.RestartPolicy == nil {
			return
		}
	}
	<-cmd.done
	c.mu.Lock()
	defer c.mu.Unlock()
	if stopped := v.healthStopping; stopped != nil && v.view.Handle == handle {
		c.mu.Unlock()
		<-stopped
		c.mu.Lock()
	}
	if c.restartsClosed || c.services[v.spec.ServiceName] != v || v.view.Handle != handle || v.changing {
		return
	}
	if v.snapshotLocked(c).State != "restarting" {
		return
	}
	// Keep the group check without pinning the output rings during backoff.
	remaining := cmd.proc.remainingGroup
	v.timer = time.AfterFunc(v.next.Sub(c.now()), func() {
		s.restartService(v, handle, remaining)
	})
}

func (s *sandboxServer) restartService(v *namedService, handle string, remaining func() bool) {
	c := s.commands
	c.mu.Lock()
	defer c.mu.Unlock()
	// Stop may have raced a fired timer. An old callback must never
	// replace a subsequent run or a new definition using the same name.
	if c.restartsClosed || c.services[v.spec.ServiceName] != v || v.view.Handle != handle || v.changing || v.view.State != "restarting" {
		return
	}
	v.timer = nil
	if remaining() {
		v.blockRestartLocked(c, "previous_group_running")
		return
	}
	// No connection owns this startup probe. A zero Call has a nil inbound
	// channel. Command exit and the existing probe deadline still cancel it.
	_, err := s.launchServiceLocked(context.Background(), v, &sandboxproto.Call{}, true)
	if err != nil && v.view.Handle == handle {
		// A probe error after launch belongs to the new run. A rejected
		// launch keeps the old receipt and never starts an unbounded loop.
		v.blockRestartLocked(c, restartLaunchFailure(err))
	}
}

func restartLaunchFailure(err error) string {
	var ge *sandboxproto.GuestError
	if errors.As(err, &ge) && ge.Code == sandboxproto.CodeLimit {
		return "capacity"
	}
	return "start_failed"
}

func (c *sandboxCommands) closeServiceRestarts() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.restartsClosed = true
	if c.stack != nil {
		c.stack.cancel()
	}
	c.events.wakeLocked()
	for _, v := range c.services {
		v.cancelEditLocked(c)
		v.stopHealthLocked()
		v.healthRestart = false
		if v.view.State == "restarting" {
			v.cancelRestartLocked()
		}
	}
}
