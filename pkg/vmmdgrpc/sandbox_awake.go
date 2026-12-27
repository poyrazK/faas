package vmmdgrpc

// keep_awake commands (ADR-20261227143703 amendment 1). A background command
// is not a call, so a session whose caller went away pauses under it. One
// started with keep_awake counts as a call in flight for as long as the
// guest says it does: vmmd holds the session awake and asks the guest with
// awake_wait. The flag lives in the guest, so a session that is resumed,
// moved or adopted after a vmmd restart is asked again.
//
// Unlike a call, the hold never refuses a pause that was asked for, a run
// limit's or an evacuation's: the capture keeps the command, which goes on
// after the resume.

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// sandboxAwakeSlack is what one awake_wait may take beyond its wait.
	sandboxAwakeSlack = 10 * time.Second
	// sandboxAwakeTries is how many times in a row the guest may fail to
	// answer before the session is left to its idle timers.
	sandboxAwakeTries = 5
)

// sandboxAwakeRetry spaces those tries.
var sandboxAwakeRetry = time.Second

// beginAwake takes the hold unless the VM is going away. While one is held
// it asks that one to look again: it may be about to end.
func (a *sandboxActivity) beginAwake() (context.Context, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.awakeCancel != nil {
		a.awakeAgain = true
		return nil, false
	}
	return a.holdAwakeLocked()
}

func (a *sandboxActivity) holdAwakeLocked() (context.Context, bool) {
	a.awakeAgain = false
	if a.pausing || a.handingOff || a.handedOff.Load() || a.gone.Load() || a.closing.Load() {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.awakeCancel, a.dirty = cancel, true
	return ctx, true
}

// endAwake ends the hold, or answers a new context when the guest is to be
// asked again.
func (a *sandboxActivity) endAwake(now time.Time) (context.Context, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.awakeCancel()
	if a.awakeAgain {
		if ctx, ok := a.holdAwakeLocked(); ok {
			return ctx, true
		}
	}
	a.awakeCancel, a.lastEnded, a.dirty = nil, now, true
	return nil, false
}

// cutAwakeLocked ends the hold's guest read; the caller holds mu.
func (a *sandboxActivity) cutAwakeLocked() {
	if a.awakeCancel != nil {
		a.awakeCancel()
	}
}

// keepAwake holds the session awake while the guest has a keep_awake command
// that counts. The hold is taken before it returns, so a caller that calls
// it before its own activity ends leaves no gap; the guest is asked after.
func (s *Server) keepAwake(instance string, act *sandboxActivity) {
	sessions, ok := s.vmm.(sandboxSessions)
	if !ok {
		return
	}
	ctx, ok := act.beginAwake()
	if !ok {
		return
	}
	s.beginActivity(instance)
	go func() {
		defer s.endActivity(instance)
		stop := make(chan struct{})
		defer close(stop)
		go func() {
			select {
			case <-act.done:
				act.closing.Store(true)
				act.mu.Lock()
				act.cutAwakeLocked()
				act.mu.Unlock()
			case <-stop:
			}
		}()
		for held := true; held; {
			s.awaitAsleep(ctx, sessions, instance, act)
			ctx, held = act.endAwake(time.Now())
		}
	}()
}

// awaitAsleep returns once no command holds the session awake, ctx ends or
// the guest cannot say.
func (s *Server) awaitAsleep(ctx context.Context, sessions sandboxSessions, instance string, act *sandboxActivity) {
	for failed := 0; ; {
		res, err := askAwake(ctx, sessions, instance, act.sandboxID)
		if ctx.Err() != nil {
			return
		}
		var refused *sandboxproto.GuestError
		switch {
		case errors.As(err, &refused):
			// A guest-init from before keep_awake has no such command.
			act.hasAwake.Store(false)
			return
		case err != nil:
			if failed++; failed >= sandboxAwakeTries {
				s.log.Warn("sandbox: the guest did not say whether a command keeps it awake", "instance", instance, "sandbox_id", act.sandboxID, "err", err)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(sandboxAwakeRetry):
			}
			continue
		}
		failed = 0
		act.hasAwake.Store(res.Commands > 0)
		if !res.Awake {
			return
		}
	}
}

func askAwake(ctx context.Context, sessions sandboxSessions, instance, sandboxID string) (sandboxproto.AwakeResult, error) {
	var res sandboxproto.AwakeResult
	ctx, cancel := context.WithTimeout(ctx, sandboxproto.MaxAwakeWaitMillis*time.Millisecond+sandboxAwakeSlack)
	defer cancel()
	conn, err := sessions.DialSandboxSession(ctx, instance, sandboxID)
	if err != nil {
		return res, err
	}
	defer func() { _ = conn.Close() }()
	err = sandboxproto.Do(ctx, conn, sandboxproto.Request{Op: sandboxproto.OpAwakeWait, WaitMillis: sandboxproto.MaxAwakeWaitMillis},
		func(uint32, []byte) error { return nil }, &res)
	return res, err
}
