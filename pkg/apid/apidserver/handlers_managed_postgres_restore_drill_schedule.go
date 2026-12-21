package apidserver

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) managedPostgresRestoreDrillSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	var schedule api.ManagedPostgresRestoreDrillSchedule
	var err error
	if r.Method == http.MethodPut || r.Method == http.MethodPatch {
		_, key, _ := authmw.AccountFromContext(r)
		if key != nil && authmw.ProjectLimitable(*key) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "restore_drill_schedule_requires_regular_credential",
				"A regular credential is required", "Use a regular credential with PostgreSQL manage permission to authorize recurring branch usage."))
			return
		}
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		query := r.URL.Query()
		if query.Has("every_seconds") || query.Has("clear_checks") {
			req, parseErr := parseManagedPostgresScheduleUpdatePreview(query)
			if parseErr != nil {
				managedPostgresProblem(w, parseErr)
				return
			}
			schedule, err = s.managedPostgres.PreviewRestoreDrillScheduleUpdate(ctx, acct.ID, id, req)
			if err == nil {
				grant, _ := postgresaccess.From(ctx)
				schedule.UpdatePreview.ApplyCommandArgs = req.CommandArgs(schedule.SourceDatabaseID, grant.Org.Slug, schedule.ScheduleRevision)
			}
		} else {
			schedule, err = s.managedPostgres.GetRestoreDrillSchedule(ctx, acct.ID, id)
		}
	case http.MethodPost:
		var proposed api.PreviewManagedPostgresRestoreDrillScheduleUpdateRequest
		if err := decodeJSON(r, &proposed); err != nil || len(proposed.Checks) == 0 {
			managedPostgresProblem(w, managedpostgres.ErrInvalid)
			return
		}
		req := api.UpdateManagedPostgresRestoreDrillScheduleRequest{EverySeconds: proposed.EverySeconds, Checks: proposed.Checks}
		schedule, err = s.managedPostgres.PreviewRestoreDrillScheduleUpdate(ctx, acct.ID, id, req)
		if err == nil {
			grant, _ := postgresaccess.From(ctx)
			schedule.UpdatePreview.ApplyCommandArgs = req.CommandArgs(schedule.SourceDatabaseID, grant.Org.Slug, schedule.ScheduleRevision)
		}
	case http.MethodPut:
		var req api.SetManagedPostgresRestoreDrillScheduleRequest
		if err := decodeJSON(r, &req); err != nil {
			managedPostgresProblem(w, managedpostgres.ErrInvalid)
			return
		}
		if _, answered := s.noCharge(w, r, acct.Plan); answered {
			return
		}
		schedule, err = s.managedPostgres.SetRestoreDrillSchedule(ctx, acct.ID, id, req)
	case http.MethodPatch:
		var req api.UpdateManagedPostgresRestoreDrillScheduleRequest
		if err := decodeJSON(r, &req); err != nil {
			managedPostgresProblem(w, managedpostgres.ErrInvalid)
			return
		}
		if _, answered := s.noCharge(w, r, acct.Plan); answered {
			return
		}
		schedule, err = s.managedPostgres.UpdateRestoreDrillSchedule(ctx, acct.ID, id, req)
		if err == nil && len(req.Checks) > 0 && schedule.ScheduleRevision != req.ScheduleRevision {
			grant, _ := postgresaccess.From(ctx)
			schedule.UpdateVerification = schedule.VerifyReplacementChecksArgs(grant.Org.Slug)
		}
	case http.MethodDelete:
		if _, answered := s.noCharge(w, r, acct.Plan); answered {
			return
		}
		schedule, err = s.managedPostgres.DisableRestoreDrillSchedule(ctx, acct.ID, id)
	}
	if err != nil {
		if !managedPostgresScheduleConflict(w, err) {
			managedPostgresProblem(w, err)
		}
		return
	}
	if r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
		s.audit.Emit(ctx, "managed_postgres.restore_drill_schedule.updated", &acct.ID, postgresaccess.AuditData(ctx, map[string]any{
			"source_database_id": schedule.SourceDatabaseID, "enabled": schedule.Enabled, "every_seconds": schedule.EverySeconds,
		}))
	}
	writeJSON(w, http.StatusOK, schedule)
}

func parseManagedPostgresScheduleUpdatePreview(query url.Values) (api.UpdateManagedPostgresRestoreDrillScheduleRequest, error) {
	var req api.UpdateManagedPostgresRestoreDrillScheduleRequest
	if values := query["every_seconds"]; len(values) != 0 {
		if len(values) != 1 {
			return req, managedpostgres.ErrInvalid
		}
		every, err := strconv.Atoi(values[0])
		if err != nil {
			return req, managedpostgres.ErrInvalid
		}
		req.EverySeconds = &every
	}
	if values := query["clear_checks"]; len(values) != 0 {
		if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
			return req, managedpostgres.ErrInvalid
		}
		req.ClearChecks = values[0] == "true"
	}
	return req, nil
}

func managedPostgresScheduleConflict(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, managedpostgres.ErrRestoreDrillScheduleRevisionChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "restore_drill_schedule_revision_changed",
			"Restore drill schedule changed", err.Error()))
	case errors.Is(err, managedpostgres.ErrRestoreDrillScheduleDisabled):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "restore_drill_schedule_disabled",
			"Restore drill schedule disabled", err.Error()))
	case errors.Is(err, managedpostgres.ErrRestoreDrillScheduleAlreadyConfigured):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "restore_drill_schedule_already_configured",
			"Restore drill schedule already configured", "Read the active schedule before planning an update."))
	case errors.Is(err, managedpostgres.ErrRestoreDrillScheduleReviewChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "restore_drill_schedule_review_changed",
			"Restore drill schedule review changed", err.Error()))
	default:
		return false
	}
	return true
}

func (s *server) runManagedPostgresRestoreDrillSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	_, key, _ := authmw.AccountFromContext(r)
	if key != nil && authmw.ProjectLimitable(*key) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "restore_drill_schedule_requires_regular_credential",
			"A regular credential is required", "Use a regular credential with PostgreSQL manage permission to authorize scheduled branch usage."))
		return
	}
	var req api.RunManagedPostgresRestoreDrillScheduleRequest
	if err := decodeJSON(r, &req); err != nil {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	if _, answered := s.noCharge(w, r, acct.Plan); answered {
		return
	}
	ctx := r.Context()
	run, created, err := s.managedPostgres.RunRestoreDrillSchedule(ctx, acct.ID, r.PathValue("id"), req)
	switch {
	case managedPostgresScheduleConflict(w, err):
		return
	case errors.Is(err, managedpostgres.ErrRestoreDrillAlreadyPending):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "restore_drill_source_busy",
			"Restore drill already pending", "Wait for the current drill to finish before starting the schedule again."))
		return
	case err != nil:
		managedPostgresProblem(w, err)
		return
	}
	w.Header().Set("Location", strings.TrimSuffix(r.URL.EscapedPath(), "/schedule/run-now")+"/"+run.RunID)
	status := http.StatusOK
	if created {
		status = http.StatusAccepted
		s.audit.Emit(ctx, "managed_postgres.restore_drill_schedule.run_started", &acct.ID, postgresaccess.AuditData(ctx, map[string]any{
			"source_database_id": run.SourceDatabaseID, "run_id": run.RunID, "schedule_revision": run.ScheduleRevision,
		}))
	}
	writeJSON(w, status, run)
}
