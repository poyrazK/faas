package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) managedPostgresRecoveryAlerts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	ctx, id := s.postgresRecoveryReadContext(r.Context(), r, acct), r.PathValue("id")
	var view api.ManagedPostgresRecoveryAlerts
	var err error
	if r.Method == http.MethodPut || r.Method == http.MethodDelete {
		if _, answered := s.noCharge(w, r, acct.Plan); answered {
			return
		}
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		view, err = s.managedPostgres.GetRecoveryAlerts(ctx, acct.ID, id)
	case http.MethodPut:
		var policy api.ManagedPostgresRecoveryAlertPolicy
		if err := decodeJSON(r, &policy); err != nil {
			managedPostgresProblem(w, managedpostgres.ErrInvalid)
			return
		}
		// Turning an existing policy off remains available if access to the
		// native operations preview has since been withdrawn.
		if policy.BackupGraceSeconds != nil && *policy.BackupGraceSeconds > 0 &&
			!s.nativePostgresOperationsEnabled(flagSubject(r, actorAccount(r, acct))) {
			managedPostgresProblem(w, managedpostgres.ErrNotFound)
			return
		}
		view, err = s.managedPostgres.SetRecoveryAlertPolicy(ctx, acct.ID, id, policy)
	case http.MethodDelete:
		view, err = s.managedPostgres.DisableRecoveryAlertPolicy(ctx, acct.ID, id)
	}
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	if r.Method == http.MethodPut || r.Method == http.MethodDelete {
		s.audit.Emit(ctx, "managed_postgres.recovery_alerts.updated", &acct.ID, postgresaccess.AuditData(ctx, map[string]any{
			"source_database_id": view.DatabaseID, "enabled": view.Policy != nil,
		}))
	}
	grant, _ := postgresaccess.From(r.Context())
	attachPostgresBackupAlertActions(view.Alerts, view.DatabaseID, grant.Org.Slug)
	writeJSON(w, http.StatusOK, view)
}
