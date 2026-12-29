package vmmdgrpc

// adr: 171 amendment 15 — a stopping vmmd serves its code runs to their end.

import (
	"context"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ExecutionDrainWait bounds how long a stopping vmmd waits for its code runs:
// the longest standard run plus its teardown. Runs of the extended class can
// outlast it. It passes beside SandboxEvacuateWait, not after it, so both stay
// inside systemd's 90 s stop timeout.
const ExecutionDrainWait = api.ExecutionTimeoutHardMaxMS*time.Millisecond + 5*time.Second

// executionDrainPoll is how often the wait looks. It must outlast the moment
// between a run's restore and its execute call, which schedd makes one after
// the other: the wait ends when two looks in a row find no call.
const executionDrainPoll = 200 * time.Millisecond

// trackExecution counts one restore or execute call until the returned func
// runs.
func (s *Server) trackExecution() func() {
	s.executionCalls.Add(1)
	s.executionStarts.Add(1)
	return func() { s.executionCalls.Add(-1) }
}

// DrainExecutions waits until no code run is starting or running, ctx ends or
// wait passes, and returns the calls still open. schedd starts none here while
// the restart notice is active, so the caller sets the notice first.
func (s *Server) DrainExecutions(ctx context.Context, wait time.Duration, log *slog.Logger) int {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(executionDrainPoll)
	defer tick.Stop()
	logged := false
	// idleAt is the start count at the last idle look, so a call that came and
	// went between two looks keeps the wait going.
	idleAt := int64(-1)
	for {
		starts, open := s.executionStarts.Load(), int(s.executionCalls.Load())
		if open == 0 {
			if idleAt == starts {
				return 0
			}
			idleAt = starts
		} else {
			idleAt = -1
			if !logged && log != nil {
				logged = true
				log.Info("vmmd: waiting for code runs before stopping", "runs", open, "wait", wait)
			}
		}
		select {
		case <-ctx.Done():
			return open
		case <-deadline.C:
			if open > 0 && log != nil {
				log.Warn("vmmd: code runs still running at stop", "runs", open)
			}
			return open
		case <-tick.C:
		}
	}
}
