package apidserver

// adr: 20261203140817

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

const devPostgresLocalLoginReapInterval = time.Minute

// issueDevPostgresLocalLogin serves POST
// /v1/dev/sessions/{project}/postgres/local-logins: a read_write and a
// migration login on the session's developer database, returned once, for
// `gregale dev --local` (ADR-20261203140817).
func (s *server) issueDevPostgresLocalLogin(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.DevPostgresLocalLoginRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	app, ok := s.devLocalLoginSession(w, r, acct, req.WorkspaceID)
	if !ok {
		return
	}
	logins, database, ok := s.devLocalLoginDatabase(w, r, app)
	if !ok {
		return
	}
	now := time.Now().UTC()
	expiresAt := now.Add(api.DevPostgresLocalLoginMaxTTL)
	if app.PreviewExpiresAt != nil && app.PreviewExpiresAt.Before(expiresAt) {
		expiresAt = app.PreviewExpiresAt.UTC()
	}
	if !expiresAt.After(now) {
		api.WriteProblem(w, api.ErrDevSessionLeaseEnded(app.Slug))
		return
	}
	issued, err := logins.Issue(r.Context(), managedpostgres.IssueLocalLoginRequest{
		AccountID: acct.ID, DatabaseID: database, AppID: app.ID, WorkspaceID: req.WorkspaceID,
		ActorUserID: actorAccount(r, acct).ID, ExpiresAt: expiresAt, MaxLive: api.DevPostgresLocalLoginsPerSession,
	})
	if err != nil {
		writeDevPostgresLocalLoginError(w, app, err)
		return
	}
	readWrite, err := managedPostgresConnectionURL(managedpostgres.CredentialReadWrite, issued.ReadWrite)
	migration, migrationErr := managedPostgresConnectionURL(managedpostgres.CredentialMigration, issued.Migration)
	if err != nil || migrationErr != nil {
		s.log.ErrorContext(r.Context(), "dev postgres local login: connection url", "app", app.ID, "err", errors.Join(err, migrationErr))
		_, _ = logins.Revoke(context.WithoutCancel(r.Context()), acct.ID, issued.Login.ID)
		api.WriteProblem(w, api.ErrCapacity("build local database login"))
		return
	}
	s.audit.Emit(r.Context(), "dev_session.postgres_local_login_issued", &acct.ID, map[string]any{
		"app_id": app.ID, "database_id": database, "local_login_id": issued.Login.ID,
		"actor_user_id": actorAccount(r, acct).ID, "expires_at": issued.Login.ExpiresAt.UTC().Format(time.RFC3339),
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, api.DevPostgresLocalLoginResponse{
		ID: issued.Login.ID, DatabaseID: database, ExpiresAt: issued.Login.ExpiresAt.UTC(),
		DatabaseURL: readWrite, MigrationDatabaseURL: migration,
	})
}

// revokeDevPostgresLocalLogin serves DELETE
// /v1/dev/sessions/{project}/postgres/local-logins/{id}?workspace_id=…
func (s *server) revokeDevPostgresLocalLogin(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.devLocalLoginSession(w, r, acct, r.URL.Query().Get("workspace_id"))
	if !ok {
		return
	}
	logins := s.devPostgresLocalLogins()
	if logins == nil {
		managedPostgresProblem(w, managedpostgres.ErrUnavailable)
		return
	}
	id := r.PathValue("id")
	login, err := logins.RevokeSessionLogin(r.Context(), acct.ID, app.ID, id)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		s.notFound(w, "no such local database login")
		return
	}
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	s.audit.Emit(r.Context(), "dev_session.postgres_local_login_revoked", &acct.ID, map[string]any{
		"app_id": app.ID, "database_id": login.DatabaseID, "local_login_id": login.ID, "actor_user_id": actorAccount(r, acct).ID,
	})
	w.WriteHeader(http.StatusNoContent)
}

// devLocalLoginSession finds the caller's developer session for the
// project and workspace, writing the problem when there is none.
func (s *server) devLocalLoginSession(w http.ResponseWriter, r *http.Request, acct state.Account, workspaceID string) (state.App, bool) {
	project := r.PathValue("project")
	if !validSlug(project) {
		s.notFound(w, "no such developer session")
		return state.App{}, false
	}
	if !validDevWorkspaceID(workspaceID) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid workspace ID", "workspace_id must be 32 lowercase hexadecimal characters"))
		return state.App{}, false
	}
	app, ok := s.developerSessionApp(r, acct, project, workspaceID)
	if !ok || !state.IsDeveloperApp(app) || state.IsAPISandbox(app) {
		s.notFound(w, "no such developer session")
		return state.App{}, false
	}
	return app, true
}

// devLocalLoginDatabase returns the session's own developer database: the
// one describeDevPostgres reports, named after the session app and bound
// to its DATABASE_URL.
func (s *server) devLocalLoginDatabase(w http.ResponseWriter, r *http.Request, app state.App) (*managedpostgres.LocalLoginService, string, bool) {
	logins := s.devPostgresLocalLogins()
	if logins == nil {
		managedPostgresProblem(w, managedpostgres.ErrUnavailable)
		return nil, "", false
	}
	postgres, err := s.describeDevPostgres(r.Context(), app)
	if err != nil {
		s.writeDevSessionStoreError(w, "load developer PostgreSQL", app.Slug, err)
		return nil, "", false
	}
	if postgres == nil {
		api.WriteProblem(w, api.ErrDevPostgresNotProvisioned(app.Slug))
		return nil, "", false
	}
	return logins, postgres.DatabaseID, true
}

func writeDevPostgresLocalLoginError(w http.ResponseWriter, app state.App, err error) {
	var limit managedpostgres.LocalLoginLimitError
	switch {
	case errors.As(err, &limit):
		api.WriteProblem(w, api.ErrDevPostgresLocalLoginLimit(limit.Live))
	case errors.Is(err, managedpostgres.ErrLocalLoginNotDevelopment), errors.Is(err, managedpostgres.ErrNotFound):
		api.WriteProblem(w, api.ErrDevPostgresNotProvisioned(app.Slug))
	default:
		managedPostgresProblem(w, err)
	}
}

// devPostgresLocalLogins returns the local-login service, built from the
// binding service on first use; nil without managed PostgreSQL.
func (s *server) devPostgresLocalLogins() *managedpostgres.LocalLoginService {
	s.devLocalLoginsMu.Lock()
	defer s.devLocalLoginsMu.Unlock()
	if s.devLocalLogins != nil || s.managedPostgresBindings == nil {
		return s.devLocalLogins
	}
	service, err := s.managedPostgresBindings.LocalLogins(s.log)
	if err != nil {
		s.log.Error("managed postgres local logins unavailable", "err", err)
		return nil
	}
	s.devLocalLogins = service
	return service
}

// revokeDevPostgresLocalLogins marks a developer session's local logins for
// revocation before its database goes. Deleting the database drops them at
// the provider and the reaper closes the rows (a deleted database counts as
// revoked), so destroying a session makes no provider calls for them.
func (s *server) revokeDevPostgresLocalLogins(ctx context.Context, app state.App) error {
	logins := s.devPostgresLocalLogins()
	if logins == nil {
		return nil
	}
	return logins.RevokeForApp(ctx, app.AccountID, app.ID)
}

// extendDevPostgresLocalLogins moves a renewed session's open local logins
// to its new lease end, at most DevPostgresLocalLoginMaxTTL after each was
// issued, so renewing the session keeps a running `dev --local` connected.
func (s *server) extendDevPostgresLocalLogins(ctx context.Context, app state.App) {
	logins := s.devPostgresLocalLogins()
	if logins == nil || app.PreviewExpiresAt == nil {
		return
	}
	if err := logins.ExtendForApp(ctx, app.AccountID, app.ID, *app.PreviewExpiresAt, api.DevPostgresLocalLoginMaxTTL); err != nil {
		s.log.WarnContext(ctx, "managed postgres local logins: extend on session renewal", "app", app.ID, "err", err)
	}
}

// runDevPostgresLocalLoginReaper revokes expired, abandoned and
// failed-to-revoke local logins.
func (s *server) runDevPostgresLocalLoginReaper(ctx context.Context) {
	ticker := time.NewTicker(devPostgresLocalLoginReapInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		logins := s.devPostgresLocalLogins()
		if logins == nil {
			continue
		}
		if _, err := logins.Reap(ctx, 100); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Warn("managed postgres local login reaper", "err", err)
		}
	}
}
