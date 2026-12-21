package managedpostgres

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// PlanRestoreDrill previews policy, current branch usage and provider history
// metadata. Starting a drill rechecks admission and reserves its copy separately.
func (s *Service) PlanRestoreDrill(ctx context.Context, accountID, sourceID string, req api.ManagedPostgresRestoreDrillPlanRequest, withinPlan func(Database) bool) (api.ManagedPostgresRestoreDrillPlan, error) {
	if !api.ValidManagedPostgresRestoreDrillTable(req.ExpectTable) || req.AppRehearsal && req.ExpectTable != "" {
		return api.ManagedPostgresRestoreDrillPlan{}, ErrInvalid
	}
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return api.ManagedPostgresRestoreDrillPlan{}, err
	}
	return s.planRestoreDrill(ctx, source, req, withinPlan)
}

func (s *Service) planRestoreDrill(ctx context.Context, source Database, req api.ManagedPostgresRestoreDrillPlanRequest, withinPlan func(Database) bool) (api.ManagedPostgresRestoreDrillPlan, error) {
	plan := api.ManagedPostgresRestoreDrillPlan{
		SourceDatabaseID: source.ID,
		EvaluatedAt:      s.now().UTC(),
		ExpectTable:      req.ExpectTable,
		CopyTTLSeconds:   int64(restoreDrillCopyTTL / time.Second),
		Billing:          "standard_branch_usage",
	}
	result := func(status, code, detail, next string) (api.ManagedPostgresRestoreDrillPlan, error) {
		plan.Status, plan.Code, plan.Detail, plan.NextAction = status, code, detail, next
		return plan, nil
	}
	store, ok := s.store.(restoreDrillBranchCounter)
	sqlDrills, sqlAvailable := s.store.(restoreDrillStore)
	if !ok || !req.AppRehearsal && !sqlAvailable {
		return result("unknown", "restore_drill_catalog_unavailable", "Gregale could not inspect restore copy capacity.", "retry_plan")
	}
	admit := s.restoreDrillAdmission
	if req.AppRehearsal {
		if err := s.SupportsAppRehearsalCopy(source); err != nil {
			return result("blocked", "rehearsal_backend_unsupported", "Use a native managed PostgreSQL database with read-only binding support.", "select_supported_database")
		}
		admit = s.admitRestoreCheckCopy
	}
	if withinPlan != nil && !withinPlan(source) {
		return result("blocked", "restore_drill_plan_limit", "The source database exceeds the current plan allowance.", "review_plan_allowance")
	}
	readiness := s.ReadRestoreReadiness(ctx, source)
	plan.RestoreReadiness = &readiness
	plan.EvaluatedAt = s.now().UTC()
	if readiness.Status == "unavailable" {
		return result("blocked", readiness.Code, readiness.Detail, "review_restore_readiness")
	}
	policyOnly := readiness.Code == "restore_history_bounds_unverified"
	point := req.PointInTime.UTC().Truncate(time.Microsecond)
	var policyPoint *time.Time
	if policyOnly && !req.AppRehearsal {
		if earliest, latest, ok := restorePolicyBounds(source, readiness, plan.EvaluatedAt); ok {
			explicit := !point.IsZero()
			if !explicit {
				point = latest.Add(-LatestRestoreLag).Truncate(time.Microsecond)
			}
			if !point.Before(earliest) && point.Before(latest) {
				policyPoint = &point
			} else if explicit {
				return result("blocked", "restore_drill_point_outside_window", "Choose a point within the provider's retention policy.", "choose_restore_point")
			}
		}
	}
	if readiness.Range != nil || req.AppRehearsal {
		earliest, latest, ok := restoreReadinessBounds(readiness)
		if req.AppRehearsal && readiness.Range == nil {
			earliest, latest, ok = source.RestoreRange(plan.EvaluatedAt)
			if policyOnly {
				earliest, latest, ok = restorePolicyBounds(source, readiness, plan.EvaluatedAt)
			}
		}
		if !ok {
			return result("unknown", "restore_window_unknown", "Gregale could not confirm usable restore bounds.", "retry_plan")
		}
		if point.IsZero() {
			point = latest.Add(-LatestRestoreLag).Truncate(time.Microsecond)
			if point.Before(earliest) {
				return result("unknown", "restore_drill_point_not_ready", "Wait for the database to have a restore point at least two seconds old.", "retry_plan")
			}
		}
		if point.Before(earliest) || !point.Before(latest) {
			return result("blocked", "restore_drill_point_outside_window", "Choose a point inside the reported restore bounds.", "choose_restore_point")
		}
		plan.PointInTime = &point
	}
	limit, err := admit(ctx, source)
	switch {
	case errors.Is(err, ErrBranchLimit):
		return result("blocked", "restore_drill_branch_limit", "The plan has no allowance for a short-lived drill copy.", "review_branch_allowance")
	case errors.Is(err, ErrProvisioningClosed):
		return result("blocked", "restore_drill_provisioning_closed", "Restore provisioning is currently closed for this owner.", "review_restore_readiness")
	case errors.Is(err, ErrFleetPaused):
		return result("blocked", "restore_drill_capacity_paused", "The platform is temporarily pausing new restore copies.", "retry_plan")
	case errors.Is(err, ErrNotInPlan), errors.Is(err, ErrQuotaExceeded):
		return result("blocked", "restore_drill_plan_limit", "The current plan or usage allowance blocks a drill copy.", "review_plan_allowance")
	case errors.Is(err, ErrUnsupported):
		if req.AppRehearsal {
			return result("blocked", "rehearsal_backend_unsupported", "The backend cannot admit an isolated rehearsal restore.", "review_restore_readiness")
		}
		return result("blocked", "restore_drill_backend_unsupported", "The backend cannot admit a restore copy with a managed read-only SQL check.", "review_restore_readiness")
	case err != nil:
		return result("unknown", "restore_drill_admission_unknown", "Gregale could not confirm admission for the drill copy.", "retry_plan")
	}
	readCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	used, err := store.readBranchAllowanceUsed(readCtx, source)
	if err != nil {
		return result("unknown", "restore_drill_branch_capacity_unknown", "Gregale could not read current branch capacity.", "retry_plan")
	}
	plan.BranchCapacity = &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: limit, Used: used, Available: max(0, int64(limit)-used)}
	if plan.BranchCapacity.Available == 0 {
		return result("blocked", "restore_drill_branch_limit", "Every short-lived branch slot is in use. Free a slot or wait for a branch to expire.", "free_branch_slot")
	}
	if req.AppRehearsal {
		if readiness.Range == nil {
			return result("ready", api.RestoreRehearsalPolicyCandidate, "The proposed point fits the restore policy. The isolated restore will verify whether history is available.", "review_rehearsal_plan")
		}
		return result("ready", "rehearsal_restore_ready", "The reported restore bounds and branch capacity support an isolated rehearsal.", "review_rehearsal_plan")
	}
	queued, err := sqlDrills.readRestoreDrillQueueUsed(readCtx, PolicySubject(ctx, source.AccountID))
	if err != nil {
		return result("unknown", "restore_drill_queue_unknown", "Gregale could not read the outstanding restore drills.", "retry_plan")
	}
	if queued >= int64(limit) {
		return result("blocked", "restore_drill_queue_full", ErrRestoreDrillQueueFull.Error(), "wait_for_restore_drills")
	}
	if policyOnly {
		// Admission and capacity are known. The selected point is based on
		// retention policy, and a drill still has to verify it.
		plan.PointInTime = policyPoint
		return result("unknown", readiness.Code, readiness.Detail, "verify_restore_point")
	}
	if readiness.Range == nil {
		return result("unknown", readiness.Code, readiness.Detail, "retry_plan")
	}
	return result("ready", "restore_drill_ready", "The reported restore bounds and current branch capacity support the proposed drill.", "start_restore_drill")
}
