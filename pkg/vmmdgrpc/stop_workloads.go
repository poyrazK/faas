package vmmdgrpc

// adr: 171 amendment 16, 20261122132055 §7 — what a stopping vmmd does for
// its code runs and sandbox sessions before it stops serving.

import (
	"context"
	"log/slog"
	"time"
)

// restartNoticeRenewEvery renews the restart notice well inside its
// api.VMMDRestartNoticeSeconds, which the stop can outlast.
const restartNoticeRenewEvery = 20 * time.Second

// SettleBeforeStop lets this vmmd's code runs end and moves its sandbox
// sessions off, within SandboxEvacuateWait in all. announce sets the
// planned-restart notice; nil means the restart has none.
//
// Sessions no successor can adopt are asked to leave first, so their captures
// run beside the wait for the runs. Adoptable ones are handed off only after
// that wait: from the handoff to the successor a session serves nobody.
func (s *Server) SettleBeforeStop(ctx context.Context, announce func(), log *slog.Logger) {
	started := time.Now()
	if announce != nil {
		announce()
		renewed := make(chan struct{})
		stop := make(chan struct{})
		go func() {
			defer close(renewed)
			tick := time.NewTicker(restartNoticeRenewEvery)
			defer tick.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tick.C:
					announce()
				}
			}
		}()
		defer func() {
			close(stop)
			<-renewed
			if time.Since(started) > time.Second {
				announce()
			}
		}()
	}
	s.askSandboxesToLeave(ctx, func(act *sandboxActivity) bool { return !s.sandboxAdopt || !act.adoptable() })
	s.DrainExecutions(ctx, ExecutionDrainWait, announce != nil, log)
	s.HandOffSandboxes(ctx)
	s.EvacuateSandboxes(ctx, max(SandboxEvacuateWait-time.Since(started), 0), log)
}

// adoptable reports whether a successor can adopt the session.
func (a *sandboxActivity) adoptable() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.adopt != nil
}
