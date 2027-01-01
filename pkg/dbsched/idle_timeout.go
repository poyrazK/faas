package dbsched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Idle timeouts and compute runs (ADR-1027 amendment 2026-12-30). apid's
// suspend timeout sweep gives each scale-to-zero database its timeout, the
// customer's or the platform default; a database it has not reached yet uses
// Config.IdleTimeout. Compute runs are the ledger's answer to when, and for
// how long, a database was awake.

// idleTimeout is how long vm runs with no activity before it is parked.
func (s *Scheduler) idleTimeout(vm VM) time.Duration {
	if vm.IdleTimeout > 0 {
		return vm.IdleTimeout
	}
	return s.cfg.IdleTimeout
}

// idleCutoff is the last activity before which vm counts as idle.
func (s *Scheduler) idleCutoff(vm VM) time.Time { return s.now().Add(-s.idleTimeout(vm)) }

// SetIdleTimeout sets a database's own idle timeout; zero returns it to
// Config.IdleTimeout. A running database is measured against it from the
// next idle sweep.
func (s *Scheduler) SetIdleTimeout(ctx context.Context, id string, timeout time.Duration) (VM, error) {
	if timeout != 0 && (timeout < api.ManagedPostgresSuspendTimeoutPolicyMinSeconds*time.Second ||
		timeout > api.ManagedPostgresSuspendTimeoutPolicyMaxSeconds*time.Second || timeout%time.Second != 0) {
		return VM{}, fmt.Errorf("dbsched: idle timeout %s: %w", timeout, ErrInvalid)
	}
	unlock := s.lock(id)
	defer unlock()
	if err := s.store.SetIdleTimeout(ctx, id, timeout); err != nil {
		return VM{}, err
	}
	return s.Get(ctx, id)
}

// ComputeRun is one stretch a database's VM ran without stopping. End is
// zero while it still runs.
type ComputeRun struct {
	Start, End time.Time
	// Units is its vCPUs, the last ones when it was resized.
	Units int64
}

// ComputeRuns is a database's runs around a window.
type ComputeRuns struct {
	Runs []ComputeRun
	// IdleTimeout is the timeout in force, zero for a deleted database.
	IdleTimeout time.Duration
}

// ComputeRuns lists the database's runs that overlap [from, to) or end
// within one idle timeout after it, deleted or not: such a run's idle stretch
// began inside the window.
func (s *Scheduler) ComputeRuns(ctx context.Context, id string, from, to time.Time) (ComputeRuns, error) {
	if from.IsZero() || !to.After(from) {
		return ComputeRuns{}, fmt.Errorf("%w: empty compute window", ErrInvalid)
	}
	var out ComputeRuns
	vm, err := s.store.Get(ctx, id)
	switch {
	case err == nil:
		out.IdleTimeout = s.idleTimeout(vm)
	case !errors.Is(err, ErrNotFound):
		return ComputeRuns{}, err
	}
	rows, err := s.store.ComputeIntervals(ctx, id, from, to.Add(out.IdleTimeout))
	if err != nil {
		return ComputeRuns{}, err
	}
	for _, run := range mergeRuns(rows) {
		// A run that only touches the window has nothing in it.
		if !run.End.IsZero() && !run.End.After(from) {
			continue
		}
		// One that starts after the window matters only as the restart of a
		// run that ended just before; the caller tells the two apart.
		out.Runs = append(out.Runs, run)
	}
	return out, nil
}

// mergeRuns joins intervals, oldest first, that follow each other without a
// gap: a resize changes the rate of a VM that keeps running.
func mergeRuns(rows []UsageRow) []ComputeRun {
	var runs []ComputeRun
	for _, r := range rows {
		if n := len(runs); n > 0 && !runs[n-1].End.IsZero() && !r.Start.After(runs[n-1].End) {
			runs[n-1].End, runs[n-1].Units = r.End, r.Rate
			continue
		}
		runs = append(runs, ComputeRun{Start: r.Start, End: r.End, Units: r.Rate})
	}
	return runs
}
