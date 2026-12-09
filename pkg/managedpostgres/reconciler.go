package managedpostgres

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const defaultReconcileInterval = 15 * time.Second

type ReconcileOutcome string

const (
	OutcomeCompleted ReconcileOutcome = "completed"
	OutcomeDeferred  ReconcileOutcome = "deferred"
	OutcomeContended ReconcileOutcome = "contended"
	OutcomeFailed    ReconcileOutcome = "failed"
)

type ReconcileObservation struct {
	DatabaseID string
	Operation  State
	Outcome    ReconcileOutcome
	Duration   time.Duration
}

type ReconcileSummary struct {
	Discovered int
	Completed  int
	Deferred   int
	Contended  int
	Failed     int
}

type ReconcilerOptions struct {
	Interval            time.Duration
	BatchSize           int
	Now                 func() time.Time
	IncludeProvisioning func() bool
	Observe             func(ReconcileObservation)
	Logger              *slog.Logger
}

// Reconciler discovers durable lifecycle intents and lets Service obtain the
// fenced lease before doing provider I/O. Provisioning can remain disabled
// while deletion recovery continues to prevent leaked upstream resources.
type Reconciler struct {
	service             *Service
	interval            time.Duration
	batchSize           int
	now                 func() time.Time
	includeProvisioning func() bool
	observe             func(ReconcileObservation)
	logger              *slog.Logger
	restoreSlots        *RestoreSlotSweeper
	branches            *BranchExpirySweeper
}

// SetBranchExpiry makes every sweep also purge branches whose TTL has ended
// (ADR-20261106103654). apid sets it once the binding service exists.
func (r *Reconciler) SetBranchExpiry(sweeper *BranchExpirySweeper) {
	r.branches = sweeper
}

// SetRestoreSlots makes every sweep also release and end restore slots
// (ADR-20261031123259). apid sets it once the binding service exists.
func (r *Reconciler) SetRestoreSlots(sweeper *RestoreSlotSweeper) {
	r.restoreSlots = sweeper
}

func NewReconciler(service *Service, options ReconcilerOptions) (*Reconciler, error) {
	if service == nil || service.store == nil {
		return nil, ErrInvalid
	}
	if options.Interval == 0 {
		options.Interval = defaultReconcileInterval
	}
	if options.BatchSize == 0 {
		options.BatchSize = 20
	}
	if options.Interval < time.Second || options.BatchSize < 1 || options.BatchSize > 100 {
		return nil, ErrInvalid
	}
	if options.Now == nil {
		options.Now = func() time.Time { return time.Now().UTC() }
	}
	if options.IncludeProvisioning == nil {
		options.IncludeProvisioning = func() bool { return false }
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	return &Reconciler{
		service:             service,
		interval:            options.Interval,
		batchSize:           options.BatchSize,
		now:                 options.Now,
		includeProvisioning: options.IncludeProvisioning,
		observe:             options.Observe,
		logger:              options.Logger,
	}, nil
}

func (r *Reconciler) Sweep(ctx context.Context) (ReconcileSummary, error) {
	var summary ReconcileSummary
	rows, err := r.service.store.Due(ctx, r.includeProvisioning(), r.batchSize, r.now())
	if err != nil {
		return summary, err
	}
	summary.Discovered = len(rows)
	var sweepErrors []error
	for _, database := range rows {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		operation := database.State
		if operation == StateFailed {
			operation = StateProvisioning
		}
		started := r.now()
		var result Database
		if database.State == StateDeleting {
			operation = StateDeleting
			if database.Restorable(r.now()) {
				result, err = r.service.reconcileScheduledDelete(ctx, database)
			} else if isRestoreDrillDatabase(database) {
				result, err = r.service.delete(ctx, database)
			} else {
				result, err = r.service.Delete(ctx, database.AccountID, database.ID)
			}
		} else {
			result, err = r.service.Reconcile(ctx, database.AccountID, database.ID)
		}
		outcome := classifyReconcileResult(result, err)
		switch outcome {
		case OutcomeCompleted:
			summary.Completed++
		case OutcomeDeferred:
			summary.Deferred++
			// A deferred database retries silently forever; without its
			// reason a restore stuck in provisioning left no trace in apid
			// (production-us live test 2026-10-14). Errors are sentinels;
			// reasons are adapter-authored, never payloads or credentials.
			if err != nil {
				r.logger.Info("managed postgres reconciliation deferred", "database", database.ID, "operation", string(operation), "error", err, "reason", LoggableReason(err))
			}
		case OutcomeContended:
			summary.Contended++
			// Ordinary lease contention carries no reason and stays quiet; a
			// provider conflict such as a restore lineage mismatch does not.
			if reason := LoggableReason(err); reason != "" {
				r.logger.Info("managed postgres reconciliation contended", "database", database.ID, "operation", string(operation), "error", err, "reason", reason)
			}
		case OutcomeFailed:
			summary.Failed++
			sweepErrors = append(sweepErrors, err)
		}
		if r.observe != nil {
			r.observe(ReconcileObservation{DatabaseID: database.ID, Operation: operation, Outcome: outcome, Duration: r.now().Sub(started)})
		}
	}
	if r.restoreSlots != nil {
		if _, err := r.restoreSlots.Sweep(ctx); err != nil {
			sweepErrors = append(sweepErrors, err)
		}
	}
	if r.branches != nil {
		if _, err := r.branches.Sweep(ctx); err != nil {
			sweepErrors = append(sweepErrors, err)
		}
	}
	return summary, errors.Join(sweepErrors...)
}

func (r *Reconciler) Run(ctx context.Context) error {
	if r.service.autoGrowAllowance != nil {
		go r.runAutoGrow(ctx)
	}
	if _, ok := r.service.store.(restoreDrillStore); ok {
		go r.runRestoreDrills(ctx)
	}
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		if _, err := r.Sweep(ctx); err != nil && ctx.Err() == nil {
			r.logger.Warn("managed postgres reconciliation sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// SweepRestoreDrills enqueues due drills and advances the private copy lifecycle independently of Sweep.
func (r *Reconciler) SweepRestoreDrills(ctx context.Context) error {
	limit := min(r.batchSize, 4)
	scheduleErr := r.service.sweepRestoreDrillSchedules(ctx, limit)
	return errors.Join(scheduleErr, r.service.sweepRestoreDrills(ctx, limit))
}

func (r *Reconciler) runRestoreDrills(ctx context.Context) {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := r.SweepRestoreDrills(ctx); err != nil && ctx.Err() == nil {
			r.logger.Warn("managed postgres restore drill sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func classifyReconcileResult(database Database, err error) ReconcileOutcome {
	if err == nil {
		if database.State == StateReady || database.State == StateDeleted {
			return OutcomeCompleted
		}
		return OutcomeDeferred
	}
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) {
		return OutcomeContended
	}
	if errors.Is(err, ErrUnavailable) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrQuotaExceeded) {
		return OutcomeDeferred
	}
	return OutcomeFailed
}

func (r *Reconciler) runAutoGrow(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		if err := r.service.autoGrowSweep(ctx, r.batchSize); err != nil && ctx.Err() == nil {
			r.logger.Warn("managed postgres auto-grow sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
