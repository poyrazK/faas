package main

import (
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func (v *namedService) stopHealthLocked() {
	if v.healthCancel != nil {
		v.healthCancel()
		v.healthCancel = nil
	}
}

// The monitor belongs to this run, independently of the startup client.
// A retry of a timed-out startup cancels the old probe before rechecking.
func (s *sandboxServer) startHealthLocked(v *namedService, cmd *backgroundCommand) {
	if v.spec.HealthCheck == nil || s.commands.restartsClosed || s.commands.stack.shuttingDown(v.view.Name) || v.changing ||
		(v.view.State != "ready" && v.view.State != "unready") {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	v.healthCancel = cancel
	go s.monitorService(ctx, v, cmd)
}

// Wait a full interval after each result. A slow probe never overlaps its
// successor. The session has two dedicated slots so checks cannot occupy
// startup wait slots or count waiting for capacity as a failed check.
func (s *sandboxServer) monitorService(ctx context.Context, v *namedService, cmd *backgroundCommand) {
	c := s.commands
	check := *v.spec.HealthCheck
	target := v.spec.Ready.WithDefaults()
	interval := time.Duration(check.IntervalMillis) * time.Millisecond
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		select {
		case <-ctx.Done():
			return
		case c.healthSlots <- struct{}{}:
		}
		start := time.Now()
		status, category := probeSandboxService(ctx, target, time.Duration(check.TimeoutMillis)*time.Millisecond)
		elapsed := time.Since(start).Milliseconds()
		<-c.healthSlots
		c.mu.Lock()
		if ctx.Err() != nil || c.restartsClosed || c.services[v.spec.ServiceName] != v ||
			v.view.Handle != cmd.handle || v.changing || v.snapshotLocked(c).ExitCode != nil {
			c.mu.Unlock()
			return
		}
		previous := v.view.Health
		restart := v.recordHealthLocked(c.now(), elapsed, status, category)
		// Initial health is a startup signal even when no recovery event fires.
		if previous.State != v.view.Health.State {
			c.stack.notifyLocked()
		}
		c.healthEventsLocked(v, previous)
		if restart {
			s.recoverUnhealthyLocked(v, cmd)
		}
		c.mu.Unlock()
		timer.Reset(interval)
	}
}

// Publish a fresh receipt. A previous status response can still be in the
// JSON encoder after the command lock is released. Only transitions consume
// history or initiate recovery, even during a sustained outage.
func (v *namedService) recordHealthLocked(now time.Time, elapsed int64, status int, category string) bool {
	h := *v.view.Health
	previous := h.State
	h.CheckedAtUnix, h.LatencyMillis = now.UnixMilli(), elapsed
	h.LastStatus, h.LastError = status, category
	if category == "" {
		h.State, h.ConsecutiveFailures, h.RecoveryBlockedReason = "healthy", 0, ""
	} else {
		h.ConsecutiveFailures++
		if h.ConsecutiveFailures >= v.spec.HealthCheck.FailureThreshold {
			h.State = "unhealthy"
		}
	}
	if h.State != previous {
		if len(h.History) == api.SandboxServiceHealthHistoryLimit {
			h.History = h.History[1:]
		}
		h.History = append(slices.Clone(h.History), api.SandboxServiceHealthChange{
			Handle: v.view.Handle, State: h.State, AtUnix: h.CheckedAtUnix,
		})
	}
	v.view.Health = &h
	p := v.spec.RestartPolicy
	if h.State != "unhealthy" || previous == h.State || p == nil || !p.RestartOnUnhealthy {
		return false
	}
	_, h.RecoveryBlockedReason = v.nextRestartLocked(now)
	return h.RecoveryBlockedReason == ""
}

// The ordinary exit watcher owns the replacement and its backoff. A
// supervisor-requested TERM can produce a canceled or even a clean exit.
// Manual actions clear healthRestart under the lock and wait for the stop.
func (s *sandboxServer) recoverUnhealthyLocked(v *namedService, cmd *backgroundCommand) {
	c := s.commands
	v.cancelEditLocked(c)
	previous := v.view.State
	v.view.State = "stopping"
	v.healthRestart = true
	v.healthStopping = make(chan struct{})
	c.mu.Unlock()
	err := stopServiceCommand(cmd)
	c.mu.Lock()
	close(v.healthStopping)
	v.healthStopping = nil
	v.snapshotLocked(c)
	if err != nil && v.view.ExitCode == nil {
		v.view.State = previous
		v.healthRestart = false
		h := *v.view.Health
		h.RecoveryBlockedReason = "stop_failed"
		v.view.Health = &h
		c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRestartBlocked, Reason: h.RecoveryBlockedReason})
	}
}
