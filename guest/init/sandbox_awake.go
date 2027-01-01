package main

// keep_awake commands (ADR-20261227143703 amendment 1): a background command
// that counts as the session's activity while it runs, so nobody has to stay
// connected. vmmd asks with awake_wait whether one does.

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxAwakePoll is how often awake_wait looks. Tests shorten it.
var sandboxAwakePoll = time.Second

// commandAwake is one keep_awake command's activity. A nil one belongs to an
// ordinary command, and every method takes it.
type commandAwake struct {
	quiet   time.Duration
	touched atomic.Pointer[time.Time]
	dropped atomic.Bool
}

func newCommandAwake(req sandboxproto.Request, now time.Time) *commandAwake {
	if !req.KeepAwake {
		return nil
	}
	a := &commandAwake{quiet: time.Duration(req.KeepAwakeQuietMillis) * time.Millisecond}
	a.touched.Store(&now)
	return a
}

// touch records output or input. The time keeps its monotonic reading, which
// stands still while the VM is paused: a resumed command is as quiet as it
// was before.
func (a *commandAwake) touch(now time.Time) {
	if a != nil && a.quiet > 0 {
		a.touched.Store(&now)
	}
}

func (a *commandAwake) drop() {
	if a != nil {
		a.dropped.Store(true)
	}
}

func (a *commandAwake) on() bool { return a != nil && !a.dropped.Load() }

func (a *commandAwake) holds(now time.Time) bool {
	return a.on() && (a.quiet == 0 || now.Sub(*a.touched.Load()) < a.quiet)
}

func (c *sandboxCommands) awakeNow() sandboxproto.AwakeResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	var out sandboxproto.AwakeResult
	for _, cmd := range c.byID {
		select {
		case <-cmd.exited:
			continue
		default:
		}
		if cmd.awake.on() {
			out.Commands++
			out.Awake = out.Awake || cmd.awake.holds(now)
		}
	}
	return out
}

// awakeWait answers once nothing holds the session awake, or after wait.
func (c *sandboxCommands) awakeWait(ctx context.Context, wait time.Duration, inbound <-chan sandboxproto.Frame) (any, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(sandboxAwakePoll)
	defer tick.Stop()
	for {
		if now := c.awakeNow(); !now.Awake {
			return now, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-inbound:
			return nil, context.Canceled
		case <-deadline.C:
			return c.awakeNow(), nil
		case <-tick.C:
		}
	}
}
