package apidserver

import (
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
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
		TargetDeploymentID: &target, RestoreDatabases: true, AcknowledgeReleases: true,
	})
	var restore rollbackDatabaseRestore
	if problem == nil {
		if !sameRestorePreviewDeployment(plan.current.ID, current) {
			api.WriteProblem(w, rollbackPreflightProblem(state.ErrCheckedRollbackChanged))
			return
		}
		restore, problem = s.planRollbackDatabaseRestore(ctx, acct, app, plan, true)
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
	sw := restore.intent
	result := api.RollbackDatabaseRestorePreview{
		CurrentDeploymentID: sw.FromDeploymentID, TargetDeploymentID: sw.TargetDeploymentID,
		SourceDatabase: api.ReleaseDatabaseRef{ID: sw.SourceDatabaseID, Name: restore.sourceName},
		TargetName:     sw.TargetName, RestorePoint: sw.RestorePoint.Format(time.RFC3339),
		UndoneReleases: make([]api.RollbackCrossedRelease, 0, len(restore.runs)),
	}
	for _, run := range restore.runs {
		result.UndoneReleases = append(result.UndoneReleases, api.RollbackCrossedRelease{
			DeploymentID: run.DeploymentID, Revision: run.Revision, Status: string(run.Status),
			StartedAt: run.StartedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	writeJSON(w, http.StatusOK, result)
}

func sameRestorePreviewDeployment(left, right string) bool {
	return strings.EqualFold(strings.ReplaceAll(left, "-", ""), strings.ReplaceAll(right, "-", ""))
}
