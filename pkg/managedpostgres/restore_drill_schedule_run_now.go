package managedpostgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

var (
	ErrRestoreDrillScheduleDisabled        = errors.New("enable a restore drill schedule before starting a scheduled run")
	ErrRestoreDrillScheduleRevisionChanged = errors.New("the restore drill schedule changed; read schedule status and review the current revision")
)

// RunRestoreDrillSchedule reserves an immediate occurrence of the schedule.
// Receipt lookup precedes admission so a retry can recover an earlier run even
// after the schedule changes or is disabled.
func (s *Service) RunRestoreDrillSchedule(ctx context.Context, accountID, sourceID string, req api.RunManagedPostgresRestoreDrillScheduleRequest) (api.ManagedPostgresRestoreDrillRun, bool, error) {
	var zero api.ManagedPostgresRestoreDrillRun
	store, ok := s.store.(restoreDrillScheduleStore)
	if !ok || s.admitScheduledRestoreDrill == nil {
		return zero, false, ErrUnsupported
	}
	if err := req.Validate(); err != nil {
		return zero, false, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return zero, false, err
	}
	runID := req.RunID(source.ID)
	existing, err := store.getRestoreDrill(ctx, source, runID)
	if err == nil {
		run, err := replayRestoreDrillScheduleRun(existing, req)
		return run, false, err
	}
	if !errors.Is(err, ErrNotFound) {
		return zero, false, err
	}
	created, startErr := s.reserveRestoreDrillScheduleRunNow(ctx, store, source, req, runID)
	// A concurrent retry can commit during admission or while we wait for the
	// reservation lock. Its receipt takes precedence over a preflight blocker.
	existing, err = store.getRestoreDrill(ctx, source, runID)
	if err == nil {
		run, err := replayRestoreDrillScheduleRun(existing, req)
		return run, created, err
	}
	if !errors.Is(err, ErrNotFound) {
		return zero, created, errors.Join(startErr, err)
	}
	if startErr != nil {
		return zero, created, startErr
	}
	return zero, created, ErrConflict
}

func replayRestoreDrillScheduleRun(existing restoreDrillRun, req api.RunManagedPostgresRestoreDrillScheduleRequest) (api.ManagedPostgresRestoreDrillRun, error) {
	if existing.ScheduleRevision == "" {
		return api.ManagedPostgresRestoreDrillRun{}, ErrConflict
	}
	if req.ScheduleRevision != "" && existing.ScheduleRevision != req.ScheduleRevision {
		return api.ManagedPostgresRestoreDrillRun{}, ErrRestoreDrillScheduleRevisionChanged
	}
	return existing.ManagedPostgresRestoreDrillRun, nil
}

func (s *Service) reserveRestoreDrillScheduleRunNow(ctx context.Context, store restoreDrillScheduleStore, source Database, req api.RunManagedPostgresRestoreDrillScheduleRequest, runID string) (bool, error) {
	schedule, err := store.getRestoreDrillSchedule(ctx, source)
	if errors.Is(err, ErrNotFound) {
		return false, ErrRestoreDrillScheduleDisabled
	}
	if err != nil {
		return false, err
	}
	if req.ScheduleRevision != "" && req.ScheduleRevision != schedule.id {
		return false, ErrRestoreDrillScheduleRevisionChanged
	}
	checks, err := schedule.rowChecks()
	if err != nil {
		return false, err
	}
	ctx = WithOwnership(ctx, schedule.org, schedule.subject)
	if err := s.admitScheduledRestoreDrill(ctx, schedule.subject, source); err != nil {
		return false, err
	}
	planCtx, cancel := context.WithTimeout(ctx, 2*defaultStoreTimeout+restoreRetentionReadTimeout)
	plan, err := s.planRestoreDrill(planCtx, source, api.ManagedPostgresRestoreDrillPlanRequest{ExpectTable: schedule.expectTable}, nil)
	cancel()
	if err != nil {
		return false, err
	}
	point, ok := scheduledRestoreDrillPoint(plan)
	if !ok || plan.BranchCapacity == nil {
		switch plan.Code {
		case "restore_drill_branch_limit":
			return false, ErrBranchLimit
		case "restore_drill_queue_full":
			return false, ErrRestoreDrillQueueFull
		default:
			return false, fmt.Errorf("%w: %s (%s)", ErrConflict, plan.Detail, plan.NextAction)
		}
	}
	run := newRestoreDrillRun(source, schedule.subject, api.StartManagedPostgresRestoreDrillRequest{
		RunID: runID, ExpectTable: schedule.expectTable, Checks: checks,
	}, point)
	run.ScheduleRevision = schedule.id
	return store.insertRestoreDrillScheduleRunNow(ctx, run, plan.BranchCapacity.Limit, schedule)
}
