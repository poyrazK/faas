package apidserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/postgresexport"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (b postgresBackupBuckets) OpenBackupObject(ctx context.Context, dest postgresexport.BackupDestination, key string) (io.ReadCloser, error) {
	bucket, err := b.load(ctx, dest)
	if err != nil {
		return nil, err
	}
	return b.server.object.OpenBackupObject(ctx, bucket, key)
}

func (s *server) postgresBackupVerificationDatabase(w http.ResponseWriter, r *http.Request, acct state.Account) (managedpostgres.Database, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if s.postgresBackupVerifications == nil {
		managedPostgresNotConfiguredProblem(w)
		return managedpostgres.Database{}, false
	}
	return s.postgresExportOwner(w, r, acct)
}

func (s *server) startManagedPostgresBackupVerification(w http.ResponseWriter, r *http.Request, acct state.Account) {
	db, ok := s.postgresBackupVerificationDatabase(w, r, acct)
	if !ok {
		return
	}
	var request api.ManagedPostgresBackupVerificationRequest
	if decodeJSONSized(r, &request, 1<<10) != nil {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	run, err := s.postgresBackupVerifications.Start(r.Context(), acct.ID, db.OrgID, db.ID, request.RequestID)
	switch {
	case errors.Is(err, postgresexport.ErrNoBackupDelivery):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "postgres_backup_not_delivered", "No portable backup has been delivered", err.Error()))
	case errors.Is(err, postgresexport.ErrBackupDeliveryUnpinned):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "postgres_backup_delivery_unpinned", "Delivery record needs a manifest checksum", err.Error()))
	case errors.Is(err, postgresexport.ErrBackupVerificationBusy):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "postgres_backup_verification_busy", "PostgreSQL backup verification is busy", err.Error()))
	case err != nil:
		managedPostgresProblem(w, err)
	default:
		s.audit.Emit(r.Context(), "managed_postgres.backup_verification.requested", &acct.ID, map[string]any{"database_id": db.ID, "run_id": run.RunID})
		code := http.StatusAccepted
		if run.Done() {
			code = http.StatusOK
		}
		writeJSON(w, code, run)
	}
}

func (s *server) getManagedPostgresBackupVerification(w http.ResponseWriter, r *http.Request, acct state.Account) {
	db, ok := s.postgresBackupVerificationDatabase(w, r, acct)
	if !ok {
		return
	}
	run, err := s.postgresBackupVerifications.Get(r.Context(), acct.ID, db.OrgID, db.ID, r.PathValue("run_id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

func (s *server) getManagedPostgresBackupVerificationStatus(w http.ResponseWriter, r *http.Request, acct state.Account) {
	db, ok := s.postgresBackupVerificationDatabase(w, r, acct)
	if !ok {
		return
	}
	status, err := s.postgresBackupVerifications.Status(r.Context(), acct.ID, db.OrgID, db.ID)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *server) getManagedPostgresBackupCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	maxAge, err := api.ParseManagedPostgresRestoreDrillMaxAge(r.URL.Query().Get("max_age"))
	if err != nil {
		managedPostgresProblem(w, fmt.Errorf("%w: %w", managedpostgres.ErrInvalid, err))
		return
	}
	check, err := s.managedPostgres.CheckBackup(r.Context(), acct.ID, r.PathValue("id"), maxAge)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	grant, _ := postgresaccess.From(r.Context())
	check.Action = check.ReadOnlyAction(grant.Org.Slug)
	writeJSON(w, http.StatusOK, check)
}
