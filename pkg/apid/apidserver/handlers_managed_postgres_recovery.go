package apidserver

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getManagedPostgresRecoveryReport(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	maxAge, err := recoveryMaxAge(r)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	report, err := s.managedPostgres.ReadRecoveryReport(s.postgresRecoveryReadContext(r.Context(), r, acct), acct.ID, maxAge)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	grant, _ := postgresaccess.From(r.Context())
	for i := range report.Items {
		db := &report.Items[i]
		attachPostgresBackupAlertActions(db.Alerts, db.DatabaseID, grant.Org.Slug)
		if backup := db.PortableBackup; backup != nil {
			backup.Action = backup.ReadOnlyAction(db.DatabaseID, grant.Org.Slug)
		}
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *server) getManagedPostgresRecoveryStatus(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	maxAge, err := recoveryMaxAge(r)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	status, err := s.managedPostgres.ReadRecoveryStatus(s.postgresRecoveryReadContext(r.Context(), r, acct), acct.ID, r.PathValue("id"), maxAge)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	grant, _ := postgresaccess.From(r.Context())
	status.Action = managedpostgres.RecoveryAction(status.Database, grant.Org.Slug)
	attachPostgresBackupAlertActions(status.Database.Alerts, status.Database.DatabaseID, grant.Org.Slug)
	if backup := status.Database.PortableBackup; backup != nil {
		backup.Action = backup.ReadOnlyAction(status.Database.DatabaseID, grant.Org.Slug)
	}
	writeJSON(w, http.StatusOK, status)
}

func attachPostgresBackupAlertActions(alerts []api.ManagedPostgresRecoveryAlert, database, org string) {
	for i := range alerts {
		alerts[i].Action = alerts[i].BackupReadAction(database, org)
	}
}

func (s *server) postgresRecoveryReadContext(ctx context.Context, r *http.Request, acct state.Account) context.Context {
	if s.nativePostgresOperationsEnabled(flagSubject(r, actorAccount(r, acct))) {
		return managedpostgres.WithPortableBackupEvidence(ctx)
	}
	return ctx
}

func recoveryMaxAge(r *http.Request) (time.Duration, error) {
	query := r.URL.Query()
	if !query.Has("max_age") {
		return api.ManagedPostgresRecoveryDefaultMaxAge, nil
	}
	age, err := api.ParseManagedPostgresRestoreDrillMaxAge(query.Get("max_age"))
	if err != nil {
		return 0, fmt.Errorf("%w: %w", managedpostgres.ErrInvalid, err)
	}
	return age, nil
}
