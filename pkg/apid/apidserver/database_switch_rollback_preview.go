package apidserver

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) previewRollbackDatabaseRestore(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	ctx, query := r.Context(), r.URL.Query()
	currentRef := strings.TrimSpace(query.Get("expected_current_deployment_id"))
	targetRef := strings.TrimSpace(query.Get("target_deployment_id"))
	if currentRef == "" || targetRef == "" {
		api.WriteProblem(w, api.ErrValidation("restore preview requires expected_current_deployment_id and target_deployment_id"))
		return
	}
	current, problem := s.resolveDeploymentRef(ctx, app.ID, currentRef)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	target, problem := s.resolveDeploymentRef(ctx, app.ID, targetRef)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if sameRestorePreviewDeployment(current, target) {
		api.WriteProblem(w, api.ErrValidation("restore preview requires a target different from the serving deployment"))
		return
	}
	store, ok := s.store.(state.CheckedRollbackPreflightStore)
	if !ok || s.databaseSwitchWorker() == nil || s.managedPostgresBindings == nil {
		api.WriteProblem(w, api.ErrDatabaseSwitchUnavailable("Managed PostgreSQL is not configured on this platform.", ""))
		return
	}
	if err := store.CheckRollbackPreflight(ctx, app.AccountID, app.ID, target, current); err != nil {
		api.WriteProblem(w, rollbackPreflightProblem(err))
		return
	}
	if !s.databaseSwitchCanVerify(w, r, app) {
		return
	}
	// Collect crossed tasks and the replacing task without requiring an
	// acknowledgement for this read. Starting the switch still requires it.
	plan, problem := s.planRollback(r, acct, app, api.RollbackRequest{
		TargetDeploymentID: &target, RestoreDatabases: true,
	})
	var restore rollbackDatabaseRestore
	if problem == nil {
		if !sameRestorePreviewDeployment(plan.current.ID, current) {
			api.WriteProblem(w, rollbackPreflightProblem(state.ErrCheckedRollbackChanged))
			return
		}
		restore, problem = s.planRollbackDatabaseRestore(ctx, acct, app, plan)
		if problem == nil {
			attempt, success := s.managedPostgres.ReadRestoreDrillSummary(ctx, restore.check.Source)
			if attempt != nil {
				restore.preview.LatestDrillStatus = attempt.Status
			}
			if success != nil && success.CheckedAt != nil {
				restore.preview.LastSuccessfulDrillAt = success.CheckedAt.UTC().Format(time.RFC3339Nano)
			}
		}
	}
	// Recheck the pair before returning a plan or blocker for it.
	if err := store.CheckRollbackPreflight(ctx, app.AccountID, app.ID, target, current); err != nil {
		api.WriteProblem(w, rollbackPreflightProblem(err))
		return
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, restore.preview)
}

// The read-only preview, confirmation and admission all describe the exact
// same switch. Include task IDs in the digest even for repeated runs of one
// deployment. These IDs are deliberately absent from the public response.
func databaseRestorePreview(sw state.DatabaseSwitch, check managedpostgres.SwitchRestorePlan, runs []state.ReleaseRun) (api.RollbackDatabaseRestorePreview, error) {
	result := api.RollbackDatabaseRestorePreview{
		CurrentDeploymentID: sw.FromDeploymentID, TargetDeploymentID: sw.TargetDeploymentID,
		SourceDatabase:   api.ReleaseDatabaseRef{ID: sw.SourceDatabaseID, Name: check.Source.Name},
		ReusedDatabaseID: check.ReusedDatabaseID,
		CapacityMode:     check.CapacityMode, SourceGraceSeconds: check.GraceSeconds,
		TargetName: sw.TargetName, RestorePoint: sw.RestorePoint.UTC().Format(time.RFC3339),
		UndoneReleases: make([]api.RollbackCrossedRelease, 0, len(runs)),
	}
	taskIDs := make([]string, 0, len(runs))
	for _, run := range runs {
		taskIDs = append(taskIDs, run.TaskID)
		result.UndoneReleases = append(result.UndoneReleases, api.RollbackCrossedRelease{
			DeploymentID: run.DeploymentID, Revision: run.Revision, Status: string(run.Status),
			StartedAt: run.StartedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	// Review includes the source data identity and whether the history
	// warning was shown. Timestamps and capacity are checked again but
	// inevitably change between preview and confirmation.
	hash, err := hashRollbackReview(struct {
		Version, AccountID, AppID, Scope string
		ProviderResource, DataResource   string
		ReusedResource                   string
		HistoryUnverified                bool
		Plan                             api.RollbackDatabaseRestorePreview
		TaskIDs                          []string
	}{
		Version: "database-restore-v3", AccountID: sw.AccountID, AppID: sw.AppID, Scope: sw.Scope,
		ProviderResource: check.Source.ProviderResourceID, DataResource: check.Source.DataResourceID,
		ReusedResource:    check.ReusedResourceID,
		HistoryUnverified: restoreHistoryUnverified(check.ReusedDatabaseID, check.Readiness), Plan: result, TaskIDs: taskIDs,
	})
	result.RestoreReadiness = check.Readiness
	if check.Limit > 0 {
		result.DatabasesUsed, result.DatabaseLimit = &check.Used, check.Limit
	}
	result.RestorePlanHash = hash
	return result, err
}

func restoreHistoryUnverified(reusedID string, r *api.ManagedPostgresRestoreReadiness) bool {
	return reusedID == "" && (r == nil || r.Range == nil || r.Status != "available" && r.Status != "limited")
}

func (restore rollbackDatabaseRestore) confirmationProblem() *api.Problem {
	plan := restore.preview
	p := api.NewProblem(http.StatusConflict, api.CodeRollbackCrossesRelease, "Confirm database restore",
		fmt.Sprintf("Roll back %s to %s and switch to %s.",
			plan.CurrentDeploymentID, plan.TargetDeploymentID, plan.TargetName)).
		WithHint(fmt.Sprintf("Writes after %s stay only in %s. Review the migrations, then confirm with acknowledge_releases and the returned restore_plan_hash.",
			plan.RestorePoint, plan.SourceDatabase.Name)).
		WithDocs("https://gregale.dev/docs/releases#rollbacks-that-restore-the-database")
	p.RestorePlanHash = plan.RestorePlanHash
	if plan.CapacityMode == "replacement" {
		p.Detail += fmt.Sprintf(" Approval reserves one additional billable database. The copy becomes permanent at cutover. The original has a %s grace period before plan limits apply.", time.Duration(plan.SourceGraceSeconds)*time.Second)
	}
	if plan.ReusedDatabaseID != "" {
		p.Detail += fmt.Sprintf(" This will reuse existing database %s (%s). Its contents may have changed since restoration.", plan.TargetName, plan.ReusedDatabaseID)
	} else if restoreHistoryUnverified(plan.ReusedDatabaseID, plan.RestoreReadiness) {
		p.Detail += " Gregale could not verify that provider history covers this point."
	}
	p.CrossedReleases = plan.UndoneReleases
	p.RestorePoints = []api.ReleaseRestorePoint{{
		DatabaseID: plan.SourceDatabase.ID, DatabaseName: plan.SourceDatabase.Name, PointInTime: plan.RestorePoint,
		Command: fmt.Sprintf("gregale postgres restore %s --name %s --point-in-time %s", plan.SourceDatabase.ID, plan.TargetName, plan.RestorePoint),
	}}
	return p
}

func sameRestorePreviewDeployment(left, right string) bool {
	return strings.EqualFold(strings.ReplaceAll(left, "-", ""), strings.ReplaceAll(right, "-", ""))
}

func (s *server) switchRestoreProblem(check managedpostgres.SwitchRestorePlan, name string, point time.Time, err error) *api.Problem {
	const manual = "Review the restore point and recovery options before rolling back."
	switch {
	case errors.Is(err, managedpostgres.ErrInvalid):
		when := point.UTC().Format(time.RFC3339)
		if r := check.Readiness; r != nil {
			if r.Status == "unavailable" {
				return api.ErrDatabaseSwitchUnavailable(r.Detail, manual)
			}
			if r.Range != nil {
				return api.ErrDatabaseSwitchUnavailable(fmt.Sprintf("The restore point %s is outside the provider's recoverable range. History starts at %s.", when, r.Range.Earliest), manual)
			}
			return api.ErrDatabaseSwitchUnavailable(fmt.Sprintf("The restore point %s is outside the provider's retention policy.", when), manual)
		}
		return api.ErrDatabaseSwitchUnavailable(fmt.Sprintf("The restore point %s must be in the past, within retention and no earlier than database creation.", when), manual)
	case errors.Is(err, managedpostgres.ErrConflict):
		if src := check.Source; src.ID != "" && (src.State != managedpostgres.StateReady || src.ProviderResourceID == "") {
			return api.ErrDatabaseSwitchUnavailable("The source database is not ready for a restore.", "Wait for it to become ready and retry.")
		}
		return api.ErrDatabaseSwitchUnavailable(fmt.Sprintf("Gregale cannot prepare %s as a compatible copy for this restore point.", name), "Check the source and any existing database with this name before retrying.")
	case errors.Is(err, managedpostgres.ErrProvisioningClosed), errors.Is(err, managedpostgres.ErrFleetPaused):
		return api.ErrDatabaseSwitchUnavailable("Managed PostgreSQL provisioning is currently paused for this account.", "Try again later.")
	case errors.Is(err, managedpostgres.ErrNotInPlan), errors.Is(err, managedpostgres.ErrQuotaExceeded):
		return api.ErrDatabaseSwitchUnavailable("A switch requires a permanent database allowed by the plan. A temporary restore slot is ineligible.", "Check the plan and available database capacity.")
	case errors.Is(err, managedpostgres.ErrNotFound):
		return api.ErrDatabaseSwitchUnavailable("The source database or restore copy is unavailable.", "Review the migration binding and retry.")
	case errors.Is(err, managedpostgres.ErrPreviewDatabase), errors.Is(err, managedpostgres.ErrUnsupported):
		return api.ErrDatabaseSwitchUnavailable("This database does not support the requested point-in-time restore.", manual)
	default:
		return customerCapacityProblem(s.log, "check database switch restore", "Rollback temporarily unavailable",
			"Gregale could not verify the database restore.", "Retry the request in a moment.", err)
	}
}
