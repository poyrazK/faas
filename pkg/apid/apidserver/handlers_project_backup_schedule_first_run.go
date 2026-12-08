package apidserver

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getProjectBackupScheduleFirstRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ctx, run, ok := s.readScopedProjectBackupScheduleFirstRun(ctx, w, r, acct)
	if !ok {
		return
	}
	run.HeadroomGate = run.GateOutcome()
	grant, _ := projectaccess.From(ctx)
	run.FollowUp = run.RecoveryFollowUp(grant.Org.Slug, false)
	if run.RetryableDeliveryFailure() && isBackupScheduleDatabaseID(run.ScheduleRevision) {
		// The first-run verdict is available even when the linked receipt
		// cannot be read. In that case omit the recovery advice.
		if receipt, problem := s.lookupBackupScheduleRecoveryReceipt(ctx, acct.ID, run.ProjectID, run.PlanID); problem == nil {
			run.Recovery = &receipt
			run.RecoveryNextStep = run.NextRecoveryStep(grant.Org.Slug, run.Recovery, s.canPlanEnvironmentBackupRefresh(r))
		}
	}
	if run.PendingDiagnostics != nil {
		run.PendingDiagnostics.FollowUp = run.PendingDiagnosticFollowUp(grant.Org.Slug)
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *server) readScopedProjectBackupScheduleFirstRun(ctx context.Context, w http.ResponseWriter, r *http.Request, acct state.Account) (context.Context, api.ProjectBackupScheduleFirstRun, bool) {
	r = r.WithContext(ctx)
	if !s.requireProjectBackupScheduleRead(w, r) {
		return nil, api.ProjectBackupScheduleFirstRun{}, false
	}
	planID := r.PathValue("plan_id")
	query, err := url.ParseQuery(r.URL.RawQuery)
	database := query.Get("database")
	if err != nil || len(query) != 1 || len(query["database"]) != 1 ||
		!isBackupScheduleDatabaseID(planID) || !isBackupScheduleDatabaseID(database) && !api.ValidManagedPostgresDatabaseName(database) {
		api.WriteProblem(w, api.ErrValidation("a database name or UUID and a reviewed plan UUID are required"))
		return nil, api.ProjectBackupScheduleFirstRun{}, false
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return nil, api.ProjectBackupScheduleFirstRun{}, false
	}
	reader, ok := s.store.(state.ProjectBackupScheduleFirstRunReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("The reviewed backup status catalog is unavailable."))
		return nil, api.ProjectBackupScheduleFirstRun{}, false
	}
	ctx, err = postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	if err != nil || managedpostgres.Organization(ctx) == "" {
		api.WriteProblem(w, api.ErrCapacity("The project PostgreSQL ownership could not be established."))
		return nil, api.ProjectBackupScheduleFirstRun{}, false
	}
	run, err := reader.ProjectBackupScheduleFirstRun(ctx, acct.ID, managedpostgres.Organization(ctx), project.ID, planID)
	if err != nil {
		writeBackupScheduleChangeError(w, err)
		return nil, api.ProjectBackupScheduleFirstRun{}, false
	}
	ref := api.ProjectEnvironmentBackupSchedulePreview{DatabaseID: run.DatabaseID, DatabaseName: run.Database}
	if !ref.MatchesDatabase(database) {
		writeBackupScheduleChangeError(w, state.ErrNotFound)
		return nil, api.ProjectBackupScheduleFirstRun{}, false
	}
	run.Project = project.Slug
	return ctx, run, true
}
