package vmmdgrpc

// adr: 171 amendment 16 — a stopping vmmd serves its code runs to their end.

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
)

// ExecutionDrainWait bounds how long a stopping vmmd waits for its code runs:
// the longest standard run plus its teardown. Runs of the extended class can
// outlast it.
const ExecutionDrainWait = api.ExecutionTimeoutHardMaxMS*time.Millisecond + executionTeardownWait

const (
	// executionTeardownWait is left for a run's teardown after its deadline.
	executionTeardownWait = 5 * time.Second
	// executionDrainPoll is how often the wait looks.
	executionDrainPoll = 100 * time.Millisecond
	// executionStartGrace is how long a restored VM counts as a run whose code
	// has not been sent yet. schedd records the start in between.
	executionStartGrace = 5 * time.Second
)

// errExecutionStopping tells schedd to restore the run on the successor. No
// VM was started.
var errExecutionStopping = status.Error(codes.Unavailable, "vmmd is restarting: restore the execution once it is back")

// executionDrain counts this vmmd's code runs, from a restore call to the end
// of the execute call. The zero value is ready to use.
type executionDrain struct {
	mu    sync.Mutex
	calls int
	// restored holds the VMs whose execute call has not come yet.
	restored map[string]time.Time
	// until is the latest deadline a stopping vmmd takes a run with; a later
	// one is refused. closed refuses every run.
	until  time.Time
	closed bool
}

// begin counts one execute call until the returned func runs.
func (d *executionDrain) begin() func() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	return d.end
}

func (d *executionDrain) end() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls--
}

// admit counts one restore call until the returned func runs, or refuses it:
// a stopping vmmd takes only runs that end before it does. ctx carries the
// run's deadline.
func (d *executionDrain) admit(ctx context.Context) (func(), error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, errExecutionStopping
	}
	if !d.until.IsZero() {
		if ends, ok := ctx.Deadline(); !ok || ends.After(d.until) {
			return nil, errExecutionStopping
		}
	}
	d.calls++
	return d.end, nil
}

// ready notes a restored VM that waits for its execute call.
func (d *executionDrain) ready(instance string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneLocked(time.Now())
	if d.restored == nil {
		d.restored = map[string]time.Time{}
	}
	d.restored[instance] = time.Now()
}

// settled notes that instance's execute call came or its VM is gone.
func (d *executionDrain) settled(instance string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.restored, instance)
}

func (d *executionDrain) pruneLocked(now time.Time) {
	for instance, at := range d.restored {
		if now.Sub(at) >= executionStartGrace {
			delete(d.restored, instance)
		}
	}
}

// openRuns counts the runs starting or running. With closing set, none left
// also refuses every later one, in the same step.
func (d *executionDrain) openRuns(closing bool) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneLocked(time.Now())
	open := d.calls + len(d.restored)
	if closing && open == 0 {
		d.closed = true
	}
	return open
}

// DrainExecutions waits until no code run is starting or running, ctx ends or
// wait passes, and returns the runs still open. With refuse set it takes
// meanwhile only runs that end within wait, and none once it returns: schedd
// repeats a refused restore on the successor while the restart notice is
// active, so the caller must have set it.
func (s *Server) DrainExecutions(ctx context.Context, wait time.Duration, refuse bool, log *slog.Logger) int {
	d := &s.executions
	if refuse {
		d.mu.Lock()
		d.until = time.Now().Add(wait - executionTeardownWait)
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			d.closed = true
			d.mu.Unlock()
		}()
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(executionDrainPoll)
	defer tick.Stop()
	logged := false
	for {
		open := d.openRuns(refuse)
		if open == 0 {
			return 0
		}
		if !logged && log != nil {
			logged = true
			log.Info("vmmd: waiting for code runs before stopping", "runs", open, "wait", wait)
		}
		select {
		case <-ctx.Done():
			return open
		case <-deadline.C:
			if log != nil {
				log.Warn("vmmd: code runs still running at stop", "runs", open)
			}
			return open
		case <-tick.C:
		}
	}
}
