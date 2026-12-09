package apidserver

import (
	"net/http"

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
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		schedule, err = s.managedPostgres.GetRestoreDrillSchedule(ctx, acct.ID, id)
	case http.MethodPut:
		_, key, _ := authmw.AccountFromContext(r)
		if key != nil && authmw.ProjectLimitable(*key) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "restore_drill_schedule_requires_regular_credential",
				"A regular credential is required", "Use a regular credential with PostgreSQL manage permission to authorize recurring branch usage."))
			return
		}
		var req api.SetManagedPostgresRestoreDrillScheduleRequest
		if err := decodeJSON(r, &req); err != nil {
			managedPostgresProblem(w, managedpostgres.ErrInvalid)
			return
		}
		if _, answered := s.noCharge(w, r, acct.Plan); answered {
			return
		}
		schedule, err = s.managedPostgres.SetRestoreDrillSchedule(ctx, acct.ID, id, req)
	case http.MethodDelete:
		if _, answered := s.noCharge(w, r, acct.Plan); answered {
			return
		}
		schedule, err = s.managedPostgres.DisableRestoreDrillSchedule(ctx, acct.ID, id)
	}
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	if r.Method == http.MethodPut || r.Method == http.MethodDelete {
		s.audit.Emit(ctx, "managed_postgres.restore_drill_schedule.updated", &acct.ID, postgresaccess.AuditData(ctx, map[string]any{
			"source_database_id": schedule.SourceDatabaseID, "enabled": schedule.Enabled, "every_seconds": schedule.EverySeconds,
		}))
	}
	writeJSON(w, http.StatusOK, schedule)
}
