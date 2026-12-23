package main

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// The command table lock protects the plan, waiters and named services.
type sandboxStack struct {
	plan                 *sandboxproto.StackPlan
	attempts             map[string]*stackAttempt
	retries              []stackRetryReceipt
	ctx                  context.Context
	cancel               context.CancelFunc
	changed              chan struct{}
	active               int
	waiters              int
	stopping, stopFailed bool
}

// The service table owns launched receipts. Keep only the stack's timing
// and any pending, blocked or pre-launch failure here.
type stackAttempt struct {
	number    int
	queued    time.Time
	elapsed   *int64
	untilExit bool
	item      api.SandboxStackItem
}

func (a *stackAttempt) millis(now time.Time) *int64 {
	if a.elapsed != nil {
		return a.elapsed
	}
	ms := max(0, now.Sub(a.queued).Milliseconds())
	return &ms
}

func (st *sandboxStack) owns(name string) bool {
	if st == nil {
		return false
	}
	_, ok := st.plan.Services[name]
	return ok
}

func (st *sandboxStack) shuttingDown(name string) bool {
	return st.owns(name) && (st.stopping || st.stopFailed)
}

func (st *sandboxStack) notifyLocked() {
	if st != nil && st.changed != nil {
		close(st.changed)
		st.changed = nil
	}
}

// Reserved names count against the definition cap even while waiting.
func (c *sandboxCommands) definitionCountLocked() int {
	count := len(c.services)
	if c.stack != nil {
		for name := range c.stack.plan.Services {
			if c.services[name] == nil {
				count++
			}
		}
	}
	return count
}

func (s *sandboxServer) stack(ctx context.Context, req sandboxproto.Request, inbound <-chan sandboxproto.Frame) (any, error) {
	c := s.commands
	var plan *sandboxproto.StackPlan
	if req.Op == sandboxproto.OpStackUp {
		var err error
		plan, err = req.StackPlan()
		if err != nil {
			return nil, sandboxError(sandboxproto.CodeInvalidRequest, "%s", err)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.restartsClosed {
		return nil, context.Canceled
	}
	wait := req.StackWaitMillis()
	// Reject an over-limit combined request before it can schedule work.
	if wait > 0 && c.stack != nil && c.stack.waiters >= maxStackWaiters {
		return nil, sandboxError(sandboxproto.CodeLimit, "the session already has %d stack waits", maxStackWaiters)
	}
	var replayed bool
	switch req.Op {
	case sandboxproto.OpStackStatus:
		return c.stackStatusLocked(), nil
	case sandboxproto.OpStackDown:
		return s.stopStackLocked() //nolint:contextcheck // Stopping the stack must finish even if the caller goes away.
	case sandboxproto.OpStackRetry:
		var err error
		replayed, err = s.retryStackLocked(req)
		if err != nil {
			return nil, err
		}
	case sandboxproto.OpStackUp:
		if err := s.admitStackLocked(plan); err != nil {
			return nil, err
		}
	}
	out, err := c.waitStackLocked(ctx, wait, inbound)
	out.Replayed = replayed
	return out, err
}

func (s *sandboxServer) admitStackLocked(plan *sandboxproto.StackPlan) error {
	c := s.commands
	if st := c.stack; st != nil {
		if st.stopping || st.stopFailed || !reflect.DeepEqual(st.plan, plan) {
			return sandboxError(sandboxproto.CodeCommandConflict, "bring down the current stack before replacing it")
		}
		return nil
	}
	for _, name := range plan.Order {
		if c.services[name] != nil {
			return sandboxError(sandboxproto.CodeCommandConflict, "service %s already exists outside the stack", name)
		}
	}
	live := 0
	for _, b := range c.byID {
		select {
		case <-b.done:
		default:
			live++
		}
	}
	if max(live, len(c.services))+len(plan.Order) > c.max {
		return sandboxError(sandboxproto.CodeLimit, "not enough session capacity for the stack")
	}
	// Admission and name reservation happen together. The caller can
	// disconnect immediately after admission without interrupting startup.
	startup, cancel := context.WithCancel(context.Background())
	st := &sandboxStack{plan: plan, attempts: make(map[string]*stackAttempt), ctx: startup, cancel: cancel}
	c.stack = st
	for _, name := range plan.Order {
		s.queueStackMemberLocked(st, name)
	}
	return nil
}

func (s *sandboxServer) queueStackMemberLocked(st *sandboxStack, name string) {
	c := s.commands
	a := &stackAttempt{number: 1, queued: c.now(), item: api.SandboxStackItem{Name: name, State: "pending"}}
	if previous := st.attempts[name]; previous != nil {
		a.number = previous.number + 1
	}
	for _, deps := range st.plan.Dependencies {
		if deps[name] == "completed_successfully" {
			a.untilExit = true
			break
		}
	}
	st.attempts[name] = a
	v := &namedService{spec: st.plan.Services[name]}
	var drain <-chan struct{}
	reprobe := false
	if old := c.services[name]; old != nil {
		if old.view.State == "unready" {
			// A timed-out readiness check still owns a live process.
			old.stopHealthLocked()
			old.view.State, old.view.Readiness = "starting", nil
			v, reprobe = old, true
		} else {
			// Only a terminal failure can be retired. Keep its history
			// but reserve the name until the new attempt launches.
			v.view = old.view
			if cmd := c.byID[old.view.Handle]; cmd != nil {
				drain = cmd.done
			}
			delete(c.services, name)
		}
	}
	go s.startStackMember(st, a, v, drain, reprobe, v.view.Handle)
}

// Each explicitly queued attempt checks dependencies once before launching.
// Later exits never recursively restart already launched dependents.
func (s *sandboxServer) startStackMember(st *sandboxStack, a *stackAttempt, v *namedService, drain <-chan struct{}, reprobe bool, handle string) {
	name := v.spec.ServiceName
	if drain != nil {
		select {
		case <-st.ctx.Done():
			return
		case <-drain:
		}
	}
	c := s.commands
	c.mu.Lock()
	defer c.mu.Unlock()
	defer func() {
		if !a.untilExit || a.item.State != "pending" {
			a.elapsed = a.millis(c.now())
		}
		st.notifyLocked()
	}()
	for c.stack == st && st.ctx.Err() == nil && st.attempts[name] == a {
		item := a.item
		if reprobe {
			if c.services[name] != v || v.view.Handle != handle || v.snapshotLocked(c).State != "starting" {
				return
			}
		} else {
			item = st.dependenciesLocked(c, name)
		}
		a.item = item
		if item.State == "blocked" {
			c.emitLocked(api.SandboxEvent{Type: api.EventServiceBlocked, Service: name, Dependency: item.BlockedBy, Reason: item.Reason})
			return
		}
		if item.BlockedBy == "" && st.active < api.SandboxReadyMaxConcurrent {
			st.active++
			defer func() { st.active-- }()
			if reprobe {
				_, _ = s.probeServiceLocked(st.ctx, v, c.byID[handle], &sandboxproto.Call{})
				return
			}
			// launchServiceLocked releases the table while waiting for
			// readiness, so independent starts can probe concurrently.
			_, err := s.launchServiceLocked(st.ctx, v, &sandboxproto.Call{}, false)
			if c.services[name] != v && err != nil {
				item.State, item.Reason = "failed", "start_failed"
				var ge *sandboxproto.GuestError
				if errors.As(err, &ge) {
					switch ge.Code {
					case sandboxproto.CodeLimit:
						item.Reason = "capacity"
					case sandboxproto.CodeUnsupported:
						item.Reason = "unsupported"
					}
				}
				a.item = item
			}
			return
		}
		changed := st.subscribeLocked()
		c.mu.Unlock()
		select {
		case <-st.ctx.Done():
		case <-changed:
		}
		c.mu.Lock()
	}
}

// Examine every dependency, so a failed prerequisite wins over another
// one still starting. Sorting keeps the reported blocker deterministic.
func (st *sandboxStack) dependenciesLocked(c *sandboxCommands, name string) api.SandboxStackItem {
	item := api.SandboxStackItem{Name: name, State: "pending"}
	deps := st.plan.Dependencies[name]
	for _, dep := range slices.Sorted(maps.Keys(deps)) {
		condition := deps[dep]
		pending := st.attempts[dep].item
		failed := pending.State == "failed" || pending.State == "blocked"
		if v := c.services[dep]; v != nil {
			view := v.snapshotLocked(c)
			satisfied, terminal := stackCondition(view, condition)
			if satisfied {
				continue
			}
			failed = terminal
		}
		if failed {
			item.State, item.BlockedBy, item.Condition, item.Reason = "blocked", dep, condition, "dependency_failed"
			return item
		}
		if item.BlockedBy == "" {
			item.BlockedBy, item.Condition = dep, condition
		}
	}
	return item
}

// The second result distinguishes a failed condition from one that can
// still be met, including while the restart supervisor replaces a run.
func stackCondition(v api.SandboxService, condition string) (bool, bool) {
	switch v.State {
	case "restarting", "stopping":
		return false, false
	case "failed", "stopped", "exited":
		ok := condition == "completed_successfully" && v.State == "exited" && v.ExitCode != nil && *v.ExitCode == 0 && !v.TimedOut
		return ok, !ok
	}
	switch condition {
	case "running":
		return true, false
	case "ready":
		return v.State == "ready", v.State == "unready"
	case "healthy":
		if v.State == "starting" {
			return false, false
		}
		if v.Health != nil {
			return v.Health.State == "healthy", v.Health.State == "unhealthy"
		}
	}
	return false, false
}

func (c *sandboxCommands) stackStatusLocked() api.SandboxStack {
	st := c.stack
	out := api.SandboxStack{State: "stopped", Items: []api.SandboxStackItem{}}
	if st == nil {
		return out
	}
	now := c.now()
	for _, name := range st.plan.Order {
		a := st.attempts[name]
		item := a.item
		if v := c.services[name]; v != nil {
			view := v.snapshotLocked(c)
			item = api.SandboxStackItem{Name: name, State: view.State, Service: &view}
		} else if item.State == "pending" {
			// Include a blocker even if the startup goroutine has not yet
			// resumed after a dependency transition.
			current := st.dependenciesLocked(c, name)
			item.BlockedBy, item.Condition = current.BlockedBy, current.Condition
		}
		item.Attempt, item.StartupMillis = a.number, a.millis(now)
		out.Items = append(out.Items, item)
	}
	out.State = out.StartupState()
	if st.stopping {
		out.State = "stopping"
	} else if st.stopFailed {
		out.State = "stop_failed"
	}
	return out
}

func (s *sandboxServer) stopStackLocked() (any, error) {
	c := s.commands
	st := c.stack
	if st == nil || st.stopping {
		return c.stackStatusLocked(), nil
	}
	for _, name := range st.plan.Order {
		if v := c.services[name]; v != nil && v.changing {
			return nil, sandboxError(sandboxproto.CodeCommandConflict, "service %s is changing", name)
		}
	}
	st.stopping = true
	st.cancel()
	// Freeze all automatic work before releasing the table for the
	// first graceful stop. A fired timer must not revive a prerequisite.
	for _, name := range st.plan.Order {
		if v := c.services[name]; v != nil {
			v.cancelEditLocked(c)
			v.stopHealthLocked()
			v.healthRestart = false
			if v.view.State == "restarting" {
				v.cancelRestartLocked()
			}
		}
	}
	for i := len(st.plan.Order) - 1; i >= 0; i-- {
		name := st.plan.Order[i]
		v := c.services[name]
		if v == nil {
			continue
		}
		req := sandboxproto.Request{Op: sandboxproto.OpServiceStop, ServiceName: name}
		if _, err := s.changeServiceLocked(context.Background(), req, v, v.snapshotLocked(c), nil); err != nil {
			// Keep ownership so a repeated down can finish cleanup.
			st.stopping, st.stopFailed = false, true
			return nil, err
		}
	}
	for _, name := range st.plan.Order {
		delete(c.services, name)
	}
	c.stack = nil
	return c.stackStatusLocked(), nil
}
