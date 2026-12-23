package main

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// All activity shares the command table lock. Publication is synchronous
// with a transition. No publisher waits for a reader or allocates a queue
// per client. Sessions without background commands never allocate the ring.
type sandboxEventLog struct {
	ring    []api.SandboxEvent
	last    int64
	changed chan struct{}
	waiters int
}

const maxSandboxEventWaiters = 4

func (l *sandboxEventLog) subscribeLocked() <-chan struct{} {
	if l.changed == nil {
		l.changed = make(chan struct{})
	}
	return l.changed
}

func (l *sandboxEventLog) wakeLocked() {
	if l.changed != nil {
		close(l.changed)
		l.changed = nil
	}
}

func (c *sandboxCommands) emitLocked(e api.SandboxEvent) {
	l := c.events
	if l.ring == nil {
		l.ring = make([]api.SandboxEvent, api.SandboxEventCapacity)
	}
	l.last++
	e.Sequence, e.AtUnix = l.last, c.now().UnixMilli()
	l.ring[(l.last-1)%api.SandboxEventCapacity] = e
	l.wakeLocked()
	if e.Service != "" {
		c.stack.notifyLocked()
	}
}

func (c *sandboxCommands) commandExitLocked(b *backgroundCommand, service string) {
	// A setup job has not finished startup until it exits. Freeze its
	// timing on that transition, independently of when status is read.
	if st := c.stack; st.owns(service) {
		if a, v := st.attempts[service], c.services[service]; a.untilExit && a.elapsed == nil && v != nil && v.view.Handle == b.handle {
			a.elapsed = a.millis(c.now())
		}
	}
	reason := b.exit.report(b.timedOut).TerminationReason
	if reason == "oom_killed" {
		c.emitLocked(api.SandboxEvent{Type: api.EventCommandOOMKilled, Handle: b.handle, Service: service})
	}
	// Copy the code so the history cannot pin the command's output rings.
	code := b.exit.code
	c.emitLocked(api.SandboxEvent{Type: api.EventCommandExited, Handle: b.handle, Service: service, ExitCode: &code, Reason: reason})
}

func (c *sandboxCommands) serviceEventLocked(v *namedService, e api.SandboxEvent) {
	e.Service, e.Handle = v.view.Name, v.view.Handle
	c.emitLocked(e)
}

func (c *sandboxCommands) healthEventsLocked(v *namedService, previous *api.SandboxServiceHealth) {
	h := v.view.Health
	if h.State == previous.State {
		return
	}
	if h.State == "unhealthy" {
		c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceUnhealthy, HTTPStatus: h.LastStatus, Reason: h.LastError})
		if h.RecoveryBlockedReason != "" {
			c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRestartBlocked, Reason: h.RecoveryBlockedReason})
		}
		return
	}
	// The first successful periodic check is a recovery only if this
	// definition had an outage, possibly on the previous command handle.
	history := previous.History
	if h.State == "healthy" && len(history) > 0 && history[len(history)-1].State == "unhealthy" {
		c.serviceEventLocked(v, api.SandboxEvent{Type: api.EventServiceRecovered, HTTPStatus: h.LastStatus})
	}
}

// Advance past non-matches, stopping just before the first matching event
// that would overflow this page. Dropped counts only overwritten slots.
func (l *sandboxEventLog) pageLocked(q api.SandboxEventQuery) api.SandboxEventPage {
	start := max(q.After, l.last-api.SandboxEventCapacity)
	page := api.SandboxEventPage{Items: []api.SandboxEvent{}, NextAfter: start, Dropped: start - q.After}
	for i := start; i < l.last; i++ {
		e := l.ring[i%api.SandboxEventCapacity]
		if q.Matches(e) {
			if len(page.Items) == q.PageSize() {
				page.HasMore = true
				break
			}
			page.Items = append(page.Items, e)
		}
		page.NextAfter = e.Sequence
	}
	return page
}

func (c *sandboxCommands) readEvents(ctx context.Context, q api.SandboxEventQuery, inbound <-chan sandboxproto.Frame) (api.SandboxEventPage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l := c.events
	if q.After > l.last {
		return api.SandboxEventPage{}, sandboxError(sandboxproto.CodeInvalidRequest, "event cursor is ahead of this session, restart at after=0")
	}
	var timer *time.Timer
	expired := false
	for {
		if c.events != l || c.restartsClosed {
			return api.SandboxEventPage{}, context.Canceled
		}
		page := l.pageLocked(q)
		if len(page.Items) > 0 || page.Dropped > 0 || q.WaitMillis == 0 || expired {
			return page, nil
		}
		if timer == nil {
			if l.waiters >= maxSandboxEventWaiters {
				return api.SandboxEventPage{}, sandboxError(sandboxproto.CodeLimit, "the session already has %d event waits", maxSandboxEventWaiters)
			}
			l.waiters++
			defer func() { l.waiters-- }()
			timer = time.NewTimer(time.Duration(q.WaitMillis) * time.Millisecond)
			defer timer.Stop()
		}
		// Subscribe before unlocking to avoid losing a transition between
		// the empty read and the wait. Unrelated events never extend it.
		q.After = page.NextAfter
		changed := l.subscribeLocked()
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			c.mu.Lock()
			return api.SandboxEventPage{}, ctx.Err()
		case <-inbound:
			c.mu.Lock()
			return api.SandboxEventPage{}, context.Canceled
		case <-timer.C:
			expired = true
		case <-changed:
		}
		c.mu.Lock()
	}
}
