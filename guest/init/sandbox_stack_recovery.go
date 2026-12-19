package main

import (
	"context"
	"crypto/sha256"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	maxStackWaiters       = 4
	maxStackRetryReceipts = 32
)

func (st *sandboxStack) subscribeLocked() <-chan struct{} {
	if st.changed == nil {
		st.changed = make(chan struct{})
	}
	return st.changed
}

// Subscribe under the same lock as the state read. Neither unrelated
// service events nor automatic restarts can extend this call's deadline.
// A down followed by a new up must never redirect an existing wait.
func (c *sandboxCommands) waitStackLocked(ctx context.Context, ms int64, inbound <-chan sandboxproto.Frame) (api.SandboxStack, error) {
	st := c.stack
	var timer *time.Timer
	expired := false
	for {
		if c.restartsClosed {
			return api.SandboxStack{}, context.Canceled
		}
		if c.stack != st {
			return api.SandboxStack{State: "stopped", WaitOutcome: "stopped", Items: []api.SandboxStackItem{}}, nil
		}
		out := c.stackStatusLocked()
		if ms == 0 {
			return out, nil
		}
		if out.WaitOutcome = out.WaitResult(); out.WaitOutcome != "" {
			return out, nil
		}
		if expired {
			out.WaitOutcome = "timeout"
			return out, nil
		}
		if timer == nil {
			st.waiters++
			defer func() { st.waiters-- }()
			timer = time.NewTimer(time.Duration(ms) * time.Millisecond)
			defer timer.Stop()
		}
		changed := st.subscribeLocked()
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			c.mu.Lock()
			return api.SandboxStack{}, ctx.Err()
		case <-inbound:
			c.mu.Lock()
			return api.SandboxStack{}, context.Canceled
		case <-timer.C:
			expired = true
		case <-st.ctx.Done():
		case <-changed:
		}
		c.mu.Lock()
	}
}

type stackRetryReceipt struct {
	digest  [sha256.Size]byte
	service string // empty selects all failures
}

// Preflight the entire selection before changing any receipt. A keyed
// repeat reads the current state even if its last attempt already failed.
func (s *sandboxServer) retryStackLocked(req sandboxproto.Request) (bool, error) {
	c := s.commands
	st, retry := c.stack, req.StackRetry
	if st == nil || st.stopping || st.stopFailed {
		return false, sandboxError(sandboxproto.CodeCommandConflict, "no active stack to retry")
	}
	key := sha256.Sum256([]byte(retry.IdempotencyKey))
	if retry.IdempotencyKey != "" {
		for _, previous := range st.retries {
			if previous.digest == key {
				if previous.service != retry.Service {
					return false, sandboxError(sandboxproto.CodeCommandConflict, "stack retry key already used with a different selector")
				}
				return true, nil
			}
		}
	}
	if !retry.Failed && !st.owns(retry.Service) {
		return false, sandboxError(sandboxproto.CodeNotFound, "no stack service named %s", retry.Service)
	}
	// Order is dependency-first. A targeted retry can wake blocked
	// descendants even after a prerequisite was fixed by a manual restart.
	branch := map[string]bool{}
	var selected []string
	for _, name := range st.plan.Order {
		direct := retry.Failed || retry.Service == name
		branch[name] = direct
		for dep := range st.plan.Dependencies[name] {
			branch[name] = branch[name] || branch[dep]
		}
		if !branch[name] {
			continue
		}
		state := st.attempts[name].item.State
		if v := c.services[name]; v != nil {
			state = v.snapshotLocked(c).State
			if direct && (v.changing || v.healthStopping != nil) {
				return false, sandboxError(sandboxproto.CodeCommandConflict, "service %s is changing", name)
			}
			if direct && state == "failed" {
				if cmd := c.byID[v.view.Handle]; cmd != nil && cmd.proc.remainingGroup() {
					return false, sandboxError(sandboxproto.CodeCommandConflict, "service %s still has running processes", name)
				}
			}
		}
		if state != "blocked" && !(direct && (state == "failed" || state == "unready")) {
			continue
		}
		spec := st.plan.Services[name]
		if spec.TimeoutMillis > req.TimeoutMillis || spec.MaxOutputBytes > req.MaxOutputBytes {
			return false, sandboxError(sandboxproto.CodeCommandConflict, "service %s exceeds the current command limits", name)
		}
		selected = append(selected, name)
	}
	for _, name := range selected {
		s.queueStackMemberLocked(st, name)
	}
	if retry.IdempotencyKey != "" {
		if len(st.retries) == maxStackRetryReceipts {
			st.retries = st.retries[1:]
		}
		st.retries = append(st.retries, stackRetryReceipt{digest: key, service: retry.Service})
	}
	st.notifyLocked()
	return false, nil
}
