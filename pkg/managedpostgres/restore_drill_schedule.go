package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const restoreDrillScheduleRetry = 5 * time.Minute

var errRestoreDrillAlreadyPending = errors.New("restore drill already pending for this source")

type restoreDrillSchedule struct {
	sourceID, account, org, subject, id string
	everySeconds                        int
	expectTable, lastRunID              string
	nextDue, retryAt                    time.Time
	code, nextAction                    string
}

type restoreDrillScheduleStore interface {
	restoreDrillStore
	getRestoreDrillSchedule(context.Context, Database) (restoreDrillSchedule, error)
	setRestoreDrillSchedule(context.Context, restoreDrillSchedule) error
	deleteRestoreDrillSchedule(context.Context, Database) error
	dueRestoreDrillSchedules(context.Context, time.Time, int) ([]restoreDrillSchedule, error)
	deferRestoreDrillSchedule(context.Context, restoreDrillSchedule, time.Time, string, string) error
	insertScheduledRestoreDrill(context.Context, restoreDrillRun, int, restoreDrillSchedule, time.Time) (bool, error)
}

func (s *Service) GetRestoreDrillSchedule(ctx context.Context, accountID, sourceID string) (api.ManagedPostgresRestoreDrillSchedule, error) {
	store, ok := s.store.(restoreDrillScheduleStore)
	if !ok {
		return api.ManagedPostgresRestoreDrillSchedule{}, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return api.ManagedPostgresRestoreDrillSchedule{}, err
	}
	return readRestoreDrillSchedule(ctx, store, source)
}

func readRestoreDrillSchedule(ctx context.Context, store restoreDrillScheduleStore, source Database) (api.ManagedPostgresRestoreDrillSchedule, error) {
	out := api.ManagedPostgresRestoreDrillSchedule{
		SourceDatabaseID: source.ID, Status: "disabled", Code: "restore_drill_schedule_disabled",
		NextAction: "set_schedule", Billing: "standard_branch_usage",
	}
	schedule, err := store.getRestoreDrillSchedule(ctx, source)
	switch {
	case err == nil:
		out.Enabled = true
		out.Status, out.Code, out.NextAction = "scheduled", "restore_drill_schedule_active", "wait_for_schedule"
		out.EverySeconds, out.ExpectTable, out.LastRunID = schedule.everySeconds, schedule.expectTable, schedule.lastRunID
		out.NextDueAt = &schedule.nextDue
		if schedule.code != "" {
			out.Status, out.Code, out.NextAction = "blocked", schedule.code, schedule.nextAction
			out.RetryAt = &schedule.retryAt
		}
	case !errors.Is(err, ErrNotFound):
		return out, err
	}
	_, out.LastSuccess, err = store.restoreDrillSummary(ctx, source)
	return out, err
}

func (s *Service) SetRestoreDrillSchedule(ctx context.Context, accountID, sourceID string, req api.SetManagedPostgresRestoreDrillScheduleRequest) (api.ManagedPostgresRestoreDrillSchedule, error) {
	var out api.ManagedPostgresRestoreDrillSchedule
	store, ok := s.store.(restoreDrillScheduleStore)
	if !ok || s.admitScheduledRestoreDrill == nil {
		return out, ErrUnsupported
	}
	if req.EverySeconds < api.ManagedPostgresRestoreDrillScheduleMinSeconds || req.EverySeconds > api.ManagedPostgresRestoreDrillScheduleMaxSeconds ||
		!api.ValidManagedPostgresRestoreDrillTable(req.ExpectTable) {
		return out, fmt.Errorf("%w: supply a cadence from one hour to 30 days and an optional schema.table check", ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return out, err
	}
	if !source.Preview.IsZero() {
		return out, ErrPreviewDatabase
	}
	if source.State == StateDeleted || source.State == StateDeleting {
		return out, ErrNotReady
	}
	subject := PolicySubject(ctx, accountID)
	if err := s.admitScheduledRestoreDrill(ctx, subject, source); err != nil {
		return out, err
	}
	due := s.now().UTC().Truncate(time.Microsecond).Add(time.Duration(req.EverySeconds) * time.Second)
	schedule := restoreDrillSchedule{
		sourceID: source.ID, account: source.AccountID, org: source.OrgID, subject: subject,
		id: uuid.NewString(), everySeconds: req.EverySeconds, expectTable: req.ExpectTable, nextDue: due, retryAt: due,
	}
	if err := store.setRestoreDrillSchedule(ctx, schedule); err != nil {
		return out, err
	}
	return readRestoreDrillSchedule(ctx, store, source)
}

func (s *Service) DisableRestoreDrillSchedule(ctx context.Context, accountID, sourceID string) (api.ManagedPostgresRestoreDrillSchedule, error) {
	var out api.ManagedPostgresRestoreDrillSchedule
	store, ok := s.store.(restoreDrillScheduleStore)
	if !ok {
		return out, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return out, err
	}
	if err := store.deleteRestoreDrillSchedule(ctx, source); err != nil {
		return out, err
	}
	return readRestoreDrillSchedule(ctx, store, source)
}

func (s *Service) sweepRestoreDrillSchedules(ctx context.Context, limit int) error {
	store, ok := s.store.(restoreDrillScheduleStore)
	if !ok || s.admitScheduledRestoreDrill == nil {
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	schedules, err := store.dueRestoreDrillSchedules(readCtx, s.now(), limit)
	cancel()
	if err != nil {
		return err
	}
	var sweepErr error
	for _, schedule := range schedules {
		if ctx.Err() != nil {
			return errors.Join(sweepErr, ctx.Err())
		}
		sweepErr = errors.Join(sweepErr, s.enqueueScheduledRestoreDrill(ctx, store, schedule))
	}
	return sweepErr
}

func (s *Service) enqueueScheduledRestoreDrill(ctx context.Context, store restoreDrillScheduleStore, schedule restoreDrillSchedule) error {
	ctx = WithOwnership(ctx, schedule.org, schedule.subject)
	deferWith := func(code, next string) error {
		writeCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
		defer cancel()
		return store.deferRestoreDrillSchedule(writeCtx, schedule, s.now().Add(restoreDrillScheduleRetry), code, next)
	}
	readCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	source, err := customerDatabase(readCtx, s.store, schedule.account, schedule.sourceID)
	if errors.Is(err, ErrNotFound) || (err == nil && source.OrgID != schedule.org) {
		cancel()
		return deferWith("restore_drill_schedule_source_unavailable", "review_source")
	}
	if err != nil {
		cancel()
		return errors.Join(err, deferWith("restore_drill_schedule_catalog_unavailable", "wait_for_retry"))
	}
	if source.State == StateDeleted {
		cancel()
		return nil
	}
	err = s.admitScheduledRestoreDrill(readCtx, schedule.subject, source)
	cancel()
	switch {
	case errors.Is(err, ErrNotInPlan), errors.Is(err, ErrQuotaExceeded):
		return deferWith("restore_drill_plan_limit", "review_plan_allowance")
	case err != nil:
		return deferWith("restore_drill_admission_unknown", "wait_for_retry")
	}

	planCtx, stopPlan := context.WithTimeout(ctx, 2*defaultStoreTimeout+restoreRetentionReadTimeout)
	plan, err := s.planRestoreDrill(planCtx, source, api.ManagedPostgresRestoreDrillPlanRequest{ExpectTable: schedule.expectTable}, nil)
	stopPlan()
	if err != nil {
		return errors.Join(err, deferWith("restore_drill_admission_unknown", "wait_for_retry"))
	}
	point, ok := scheduledRestoreDrillPoint(source, plan)
	if !ok {
		return deferWith(plan.Code, plan.NextAction)
	}

	req := api.StartManagedPostgresRestoreDrillRequest{
		RunID:       uuid.NewSHA1(uuid.NameSpaceOID, []byte("gregale-postgres-restore-drill-schedule:"+schedule.id+":"+strconv.FormatInt(schedule.nextDue.UnixMicro(), 10))).String(),
		ExpectTable: schedule.expectTable,
	}
	run := newRestoreDrillRun(source, schedule.subject, req, point)
	every := time.Duration(schedule.everySeconds) * time.Second
	nextDue := schedule.nextDue.Add((max(0, s.now().Sub(schedule.nextDue))/every + 1) * every)
	_, err = store.insertScheduledRestoreDrill(ctx, run, plan.BranchCapacity.Limit, schedule, nextDue)
	switch {
	case errors.Is(err, errRestoreDrillAlreadyPending):
		return deferWith("restore_drill_source_busy", "wait_for_restore_drills")
	case errors.Is(err, ErrRestoreDrillQueueFull):
		return deferWith("restore_drill_queue_full", "wait_for_restore_drills")
	case errors.Is(err, ErrBranchLimit):
		return deferWith("restore_drill_branch_limit", "free_branch_slot")
	case err != nil:
		return errors.Join(err, deferWith("restore_drill_schedule_catalog_unavailable", "wait_for_retry"))
	default:
		return nil
	}
}

// A restore itself verifies the point when a backend reports a retention
// policy without actual history bounds. Use the same bounds as a manual
// drill and only proceed after the plan has confirmed admission and capacity.
func scheduledRestoreDrillPoint(source Database, plan api.ManagedPostgresRestoreDrillPlan) (time.Time, bool) {
	if plan.Status == "ready" {
		return *plan.PointInTime, true
	}
	if plan.Code == "restore_history_bounds_unverified" && plan.BranchCapacity != nil {
		earliest, latest, ok := restorePolicyBounds(source, *plan.RestoreReadiness, plan.EvaluatedAt)
		point := latest.Add(-LatestRestoreLag).Truncate(time.Microsecond)
		if ok && !point.Before(earliest) {
			return point, true
		}
	}
	return time.Time{}, false
}
