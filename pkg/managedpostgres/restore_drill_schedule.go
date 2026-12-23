package managedpostgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const restoreDrillScheduleRetry = 5 * time.Minute

var ErrRestoreDrillAlreadyPending = errors.New("restore drill already pending for this source")
var ErrRestoreDrillScheduleAlreadyConfigured = errors.New("a restore drill schedule is already configured")
var ErrRestoreDrillScheduleReviewChanged = errors.New("the replacement checks or cadence changed since the preview; review the current schedule again")

type restoreDrillSchedule struct {
	sourceID, account, org, subject, id string
	everySeconds                        int
	expectTable, lastRunID              string
	nextDue, retryAt, revisionStartedAt time.Time
	code, nextAction                    string
	checkDefinitions                    []byte
}

func (s restoreDrillSchedule) rowChecks() ([]api.ManagedPostgresRestoreDrillRowCheck, error) {
	if len(s.checkDefinitions) == 0 {
		return nil, nil
	}
	var checks []api.ManagedPostgresRestoreDrillRowCheck
	if err := json.Unmarshal(s.checkDefinitions, &checks); err != nil || len(checks) == 0 ||
		api.ValidateManagedPostgresRestoreDrillChecks(checks) != nil {
		return nil, ErrConflict
	}
	return checks, nil
}

type restoreDrillScheduleStore interface {
	restoreDrillStore
	getRestoreDrillSchedule(context.Context, Database) (restoreDrillSchedule, error)
	scheduledRestoreDrillSummary(context.Context, Database, string) (attempt, success *api.ManagedPostgresRestoreDrillRun, err error)
	setRestoreDrillSchedule(context.Context, restoreDrillSchedule, bool) error
	updateRestoreDrillSchedule(context.Context, string, restoreDrillSchedule, bool) (restoreDrillSchedule, error)
	deleteRestoreDrillSchedule(context.Context, Database) error
	dueRestoreDrillSchedules(context.Context, time.Time, int) ([]restoreDrillSchedule, error)
	deferRestoreDrillSchedule(context.Context, restoreDrillSchedule, time.Time, string, string) error
	insertScheduledRestoreDrill(context.Context, restoreDrillRun, int, restoreDrillSchedule, time.Time) (bool, error)
	insertRestoreDrillScheduleRunNow(context.Context, restoreDrillRun, int, restoreDrillSchedule) (bool, error)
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
		out, err = restoreDrillScheduleView(schedule)
		if err != nil {
			return out, err
		}
		if len(out.CheckNames) != 0 {
			out.LastScheduledAttempt, _, err = store.scheduledRestoreDrillSummary(ctx, source, schedule.id)
			if err != nil {
				return out, err
			}
			// A concurrent enqueue can advance the pointer after the schedule read.
			if out.LastScheduledAttempt != nil && out.LastScheduledAttempt.RunID != out.LastRunID {
				out.LastScheduledAttempt = nil
			}
		}
	case !errors.Is(err, ErrNotFound):
		return out, err
	}
	_, out.LastSuccess, err = store.restoreDrillSummary(ctx, source)
	return out, err
}

func restoreDrillScheduleView(schedule restoreDrillSchedule) (api.ManagedPostgresRestoreDrillSchedule, error) {
	out := api.ManagedPostgresRestoreDrillSchedule{
		SourceDatabaseID: schedule.sourceID, Enabled: true, Status: "scheduled", Code: "restore_drill_schedule_active",
		NextAction: "wait_for_schedule", Billing: "standard_branch_usage", ScheduleRevision: schedule.id,
		EverySeconds: schedule.everySeconds, ExpectTable: schedule.expectTable, LastRunID: schedule.lastRunID,
		NextDueAt: &schedule.nextDue,
	}
	checks, err := schedule.rowChecks()
	if err != nil {
		return out, err
	}
	for _, check := range checks {
		out.CheckNames = append(out.CheckNames, check.Name)
	}
	if schedule.code != "" {
		out.Status, out.Code, out.NextAction = "blocked", schedule.code, schedule.nextAction
		out.RetryAt = &schedule.retryAt
	}
	return out, nil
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
	if err := api.ValidateManagedPostgresRestoreDrillChecks(req.Checks); err != nil {
		return out, fmt.Errorf("%w: %w", ErrInvalid, err)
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
	if len(req.Checks) != 0 {
		schedule.checkDefinitions, err = json.Marshal(req.Checks)
		if err != nil {
			return out, err
		}
	}
	if err := store.setRestoreDrillSchedule(ctx, schedule, req.CreateOnly); err != nil {
		return out, err
	}
	if req.CreateOnly {
		return restoreDrillScheduleView(schedule)
	}
	return readRestoreDrillSchedule(ctx, store, source)
}

// PreviewRestoreDrillScheduleUpdate describes the effect of editing the active revision.
func (s *Service) PreviewRestoreDrillScheduleUpdate(ctx context.Context, accountID, sourceID string, req api.UpdateManagedPostgresRestoreDrillScheduleRequest) (api.ManagedPostgresRestoreDrillSchedule, error) {
	if err := req.Validate(); err != nil {
		return api.ManagedPostgresRestoreDrillSchedule{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if req.ScheduleRevision != "" || req.ReviewDigest != "" {
		return api.ManagedPostgresRestoreDrillSchedule{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	_, _, current, err := s.activeRestoreDrillScheduleForUpdate(ctx, accountID, sourceID)
	if err != nil {
		return api.ManagedPostgresRestoreDrillSchedule{}, err
	}
	out, err := restoreDrillScheduleView(current)
	if err != nil {
		return out, err
	}
	checks, err := current.rowChecks()
	if err != nil {
		return out, err
	}
	subjectChanged := current.subject != PolicySubject(ctx, accountID)
	out.UpdatePreview = previewRestoreDrillScheduleUpdate(out, checks, req, s.now().UTC().Truncate(time.Microsecond), subjectChanged)
	return out, nil
}

func previewRestoreDrillScheduleUpdate(current api.ManagedPostgresRestoreDrillSchedule, checks []api.ManagedPostgresRestoreDrillRowCheck, req api.UpdateManagedPostgresRestoreDrillScheduleRequest, at time.Time, subjectChanged bool) *api.ManagedPostgresRestoreDrillScheduleUpdatePreview {
	preview := &api.ManagedPostgresRestoreDrillScheduleUpdatePreview{
		EverySeconds: current.EverySeconds, NextDueAt: *current.NextDueAt,
		CheckNames: append([]string{}, current.CheckNames...), StrictEvidence: "unchanged",
	}
	if req.EverySeconds != nil {
		preview.EverySeconds = *req.EverySeconds
	}
	if req.ClearChecks {
		preview.CheckNames = []string{}
	}
	checksChanged := req.ClearChecks && len(checks) > 0
	if len(req.Checks) > 0 {
		preview.CheckNames = make([]string, len(req.Checks))
		for i, check := range req.Checks {
			preview.CheckNames[i] = check.Name
		}
		preview.CheckChanges = diffRestoreDrillChecks(checks, req.Checks)
		preview.ReviewDigest = req.ChecksReviewDigest(current.SourceDatabaseID, current.ScheduleRevision)
		checksChanged = !slices.Equal(checks, req.Checks)
	}
	preview.ChangesRevision = preview.EverySeconds != current.EverySeconds || checksChanged || subjectChanged
	if preview.ChangesRevision {
		preview.NextDueAt = at.Add(time.Duration(preview.EverySeconds) * time.Second)
		switch {
		case len(preview.CheckNames) > 0:
			preview.StrictEvidence = "fresh_run_required"
		case len(current.CheckNames) > 0:
			preview.StrictEvidence = "checks_required"
		}
	}
	return preview
}

func diffRestoreDrillChecks(before, after []api.ManagedPostgresRestoreDrillRowCheck) *api.ManagedPostgresRestoreDrillCheckChanges {
	oldChecks := make(map[string]api.ManagedPostgresRestoreDrillRowCheck, len(before))
	for _, check := range before {
		oldChecks[check.Name] = check
	}
	newNames := make(map[string]bool, len(after))
	diff := &api.ManagedPostgresRestoreDrillCheckChanges{Added: []string{}, Removed: []string{}, Modified: []string{}}
	var retainedBefore, retainedAfter []string
	for _, check := range after {
		newNames[check.Name] = true
		if old, exists := oldChecks[check.Name]; exists {
			retainedAfter = append(retainedAfter, check.Name)
			if old != check {
				diff.Modified = append(diff.Modified, check.Name)
			}
		} else {
			diff.Added = append(diff.Added, check.Name)
		}
	}
	for _, check := range before {
		if newNames[check.Name] {
			retainedBefore = append(retainedBefore, check.Name)
		} else {
			diff.Removed = append(diff.Removed, check.Name)
		}
	}
	diff.OrderChanged = !slices.Equal(retainedBefore, retainedAfter)
	return diff
}

// UpdateRestoreDrillSchedule commits only the requested edits to the reviewed revision.
func (s *Service) UpdateRestoreDrillSchedule(ctx context.Context, accountID, sourceID string, req api.UpdateManagedPostgresRestoreDrillScheduleRequest) (api.ManagedPostgresRestoreDrillSchedule, error) {
	var out api.ManagedPostgresRestoreDrillSchedule
	if err := req.Validate(); err != nil {
		return out, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if req.ScheduleRevision == "" {
		return out, fmt.Errorf("%w: schedule_revision is required for a schedule update", ErrInvalid)
	}
	if s.admitScheduledRestoreDrill == nil {
		return out, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	store, source, current, err := s.activeRestoreDrillScheduleForUpdate(ctx, accountID, sourceID)
	if err != nil {
		return out, err
	}
	if current.id != req.ScheduleRevision {
		return out, ErrRestoreDrillScheduleRevisionChanged
	}
	if len(req.Checks) > 0 && req.ReviewDigest != req.ChecksReviewDigest(source.ID, current.id) {
		return out, ErrRestoreDrillScheduleReviewChanged
	}
	out, err = restoreDrillScheduleView(current)
	if err != nil {
		return out, err
	}
	at := s.now().UTC().Truncate(time.Microsecond)
	checks, err := current.rowChecks()
	if err != nil {
		return out, err
	}
	subject := PolicySubject(ctx, accountID)
	preview := previewRestoreDrillScheduleUpdate(out, checks, req, at, current.subject != subject)
	if !preview.ChangesRevision {
		return out, nil
	}
	if err := s.admitScheduledRestoreDrill(ctx, subject, source); err != nil {
		return out, err
	}
	edited := current
	edited.subject = subject
	edited.id, edited.everySeconds = uuid.NewString(), preview.EverySeconds
	edited.nextDue, edited.revisionStartedAt = preview.NextDueAt, at
	edited.checkDefinitions = nil
	if len(req.Checks) > 0 {
		edited.checkDefinitions, err = json.Marshal(req.Checks)
		if err != nil {
			return out, err
		}
	}
	saved, err := store.updateRestoreDrillSchedule(ctx, current.id, edited, req.ClearChecks)
	if err != nil {
		return out, err
	}
	return restoreDrillScheduleView(saved)
}

func (s *Service) activeRestoreDrillScheduleForUpdate(ctx context.Context, accountID, sourceID string) (restoreDrillScheduleStore, Database, restoreDrillSchedule, error) {
	store, ok := s.store.(restoreDrillScheduleStore)
	if !ok {
		return nil, Database{}, restoreDrillSchedule{}, ErrUnsupported
	}
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return nil, Database{}, restoreDrillSchedule{}, err
	}
	if !source.Preview.IsZero() {
		return nil, Database{}, restoreDrillSchedule{}, ErrPreviewDatabase
	}
	if source.State == StateDeleted || source.State == StateDeleting {
		return nil, Database{}, restoreDrillSchedule{}, ErrNotReady
	}
	schedule, err := store.getRestoreDrillSchedule(ctx, source)
	if errors.Is(err, ErrNotFound) {
		err = ErrRestoreDrillScheduleDisabled
	}
	return store, source, schedule, err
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
	point, ok := scheduledRestoreDrillPoint(plan)
	if !ok {
		return deferWith(plan.Code, plan.NextAction)
	}

	checks, err := schedule.rowChecks()
	if err != nil {
		return deferWith("restore_drill_schedule_checks_unavailable", "review_schedule_checks")
	}
	req := api.StartManagedPostgresRestoreDrillRequest{
		RunID:       uuid.NewSHA1(uuid.NameSpaceOID, []byte("gregale-postgres-restore-drill-schedule:"+schedule.id+":"+strconv.FormatInt(schedule.nextDue.UnixMicro(), 10))).String(),
		ExpectTable: schedule.expectTable,
		Checks:      checks,
	}
	run := newRestoreDrillRun(source, schedule.subject, req, point)
	if len(checks) != 0 {
		run.ScheduleRevision = schedule.id
	}
	every := time.Duration(schedule.everySeconds) * time.Second
	nextDue := schedule.nextDue.Add((max(0, s.now().Sub(schedule.nextDue))/every + 1) * every)
	_, err = store.insertScheduledRestoreDrill(ctx, run, plan.BranchCapacity.Limit, schedule, nextDue)
	switch {
	case errors.Is(err, ErrRestoreDrillAlreadyPending):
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
func scheduledRestoreDrillPoint(plan api.ManagedPostgresRestoreDrillPlan) (time.Time, bool) {
	if plan.PointInTime != nil && (plan.Status == "ready" || plan.CanVerifyPolicyPoint()) {
		return *plan.PointInTime, true
	}
	return time.Time{}, false
}
