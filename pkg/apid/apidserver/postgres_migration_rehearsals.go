package apidserver

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/managedpg"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) startPostgresMigrationRehearsal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.postgresRehearsalRollout.Allows(acct.ID) || s.postgresRehearsals == nil || s.managedPostgresBindings == nil {
		s.notFound(w, "managed migration rehearsals are unavailable")
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.PostgresMigrationRehearsalRequest
	if decodeJSONSized(r, &req, managedpg.MigrationRehearsalMaxRequestBytes) != nil {
		api.WriteProblem(w, api.ErrValidation("invalid migration rehearsal request"))
		return
	}
	if err := managedpg.ValidateMigrationRehearsal(req); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if app.AccountID != acct.ID {
		s.notFound(w, "no such source app")
		return
	}
	run, err := s.reservePostgresMigrationRehearsal(r.Context(), app, req, managedpg.HostedMigrationOptions{})
	if errors.Is(err, managedpg.ErrMigrationRehearsalConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "rehearsal_conflict", "Migration rehearsal conflict", "An active rehearsal already exists or the attempt ID belongs to a different plan."))
		return
	}
	if err != nil {
		if problem := api.AsProblem(err); problem != nil {
			if problem.Code == "rehearsal_app_unavailable" {
				s.notFound(w, "no such source app")
				return
			}
			api.WriteProblem(w, problem)
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not reserve the managed migration rehearsal"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusAccepted, run)
}

func (s *server) reservePostgresMigrationRehearsal(ctx context.Context, app state.App, req api.PostgresMigrationRehearsalRequest, options managedpg.HostedMigrationOptions) (api.PostgresMigrationRehearsal, error) {
	ctx, err := s.rehearsalOwnership(ctx, app.AccountID)
	if err != nil {
		return api.PostgresMigrationRehearsal{}, api.ErrCapacity("managed migration rehearsal ownership unavailable")
	}
	if app.Status == state.AppDeleted || app.PreviewOfSlug != "" || app.OrgID != "" && app.OrgID != managedpostgres.Organization(ctx) {
		return api.PostgresMigrationRehearsal{}, api.NewProblem(http.StatusNotFound, "rehearsal_app_unavailable", "App unavailable", "Choose an app in your personal workspace.")
	}
	return s.postgresRehearsals.StartHosted(ctx, app.AccountID, app.ID, req, options, func() error {
		return s.requirePostgresMigrationBinding(ctx, app.AccountID, app.ID, req.SourceDatabaseID)
	})
}

func (s *server) requirePostgresMigrationBinding(ctx context.Context, accountID, appID, databaseID string) error {
	if s.managedPostgresBindings == nil {
		return managedpostgres.ErrUnavailable
	}
	bindings, err := s.managedPostgresBindings.List(ctx, accountID, databaseID)
	if err != nil {
		return api.NewProblem(http.StatusConflict, "rehearsal_database_unavailable", "Migration database unavailable", "Choose a managed database owned by this app's account.")
	}
	if !slices.ContainsFunc(bindings, func(b managedpostgres.Binding) bool {
		return b.AppID == appID && b.Scope == api.DefaultEnvScope && b.Access == managedpostgres.CredentialMigration && b.State == managedpostgres.BindingStateReady
	}) {
		return api.NewProblem(http.StatusConflict, "rehearsal_migration_binding_required", "Migration binding required", "Choose a database with a ready migration binding for this app in its default environment.")
	}
	return nil
}

func (s *server) getPostgresMigrationRehearsal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.postgresRehearsals == nil || !managedpg.ValidMigrationRunID(r.PathValue("run")) {
		s.notFound(w, "no such migration rehearsal")
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	run, err := s.postgresRehearsals.Get(r.Context(), acct.ID, app.ID, r.PathValue("run"))
	if errors.Is(err, pgx.ErrNoRows) {
		s.notFound(w, "no such migration rehearsal")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the managed migration rehearsal"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, run)
}

func (s *server) rehearsalOwnership(ctx context.Context, account string) (context.Context, error) {
	return postgresaccess.PersonalContext(ctx, s.store, account)
}

func (s *server) runPostgresMigrationRehearsals(ctx context.Context) {
	if s.postgresRehearsals == nil || s.managedPostgres == nil {
		return
	}
	w := managedpg.MigrationRehearsalWorker{Store: s.postgresRehearsals, Databases: s.managedPostgres, Ownership: s.rehearsalOwnership, Logger: s.log}
	if !s.postgresRehearsalRollout.Off() && s.managedPostgresBindings != nil {
		go s.postgresMigrationPullRequests().Run(ctx)
	}
	w.Run(ctx, !s.postgresRehearsalRollout.Off())
}
