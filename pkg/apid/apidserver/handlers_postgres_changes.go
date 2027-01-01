package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	commitwork "github.com/onebox-faas/faas/pkg/commit"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Postgres change workers (ADR-20261112140000): an app declares feeds of a
// database; changes are captured into the database's Commit outbox and the
// relay enqueues them into one of the app's queues.

const postgresChangesBodyLimit = 64 << 10

func postgresChangesSourceName(app state.App) string {
	return "postgres-changes-" + app.ID
}

// postgresChangesStore gates the request on the release flag and the plan
// and returns the store surface the handlers need.
func (s *server) postgresChangesStore(w http.ResponseWriter, acct state.Account, app state.App) (state.CommitChangesStore, bool) {
	if !s.platformFlagFor(platformflags.PostgresChanges, appFlagSubject(acct, app)) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "postgres_changes_unavailable",
			"Postgres change workers unavailable", "Postgres change workers are not released to this account yet"))
		return nil, false
	}
	if api.MustLimitsFor(acct.Plan).MaxQueueDepth == 0 {
		api.WriteProblem(w, api.ErrPlanFeatureGated("postgres_changes", acct.Plan))
		return nil, false
	}
	store, ok := s.store.(state.CommitChangesStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("postgres changes store unavailable"))
		return nil, false
	}
	return store, true
}

func (s *server) putPostgresChanges(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.postgresChangesStore(w, acct, app)
	if !ok {
		return
	}
	var req api.PutPostgresChangesRequest
	if !decodeJSONLimit(w, r, &req, postgresChangesBodyLimit) {
		return
	}
	deployment, problem := postgresChangesDeploymentQuery(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := req.Validate(); problem != nil {
		api.WriteProblem(w, api.ErrValidation(problem.Error()))
		return
	}
	if problem := s.applyDeploymentPostgresChanges(r.Context(), store, acct, app, deployment, &req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.writePostgresChanges(w, r, acct, app, http.StatusOK)
}

// applyPostgresChanges saves an app's postgres_changes block and, for a
// managed database, installs capture. The PUT route and source deploys
// (GitHub pushes, source refs) share it, so a pushed gregale.yaml applies the
// block like `gregale deploy` does (async assessment 2026-11-28).
func (s *server) applyPostgresChanges(ctx context.Context, store state.CommitChangesStore, acct state.Account, app state.App, req api.PutPostgresChangesRequest, deploymentID string) *api.Problem {
	if err := req.Validate(); err != nil {
		return api.ErrValidation(err.Error())
	}
	var database managedpostgres.Database
	if req.Database != "" {
		var problem *api.Problem
		if ctx, database, problem = s.postgresChangesDatabase(ctx, acct, req.Database); problem != nil {
			return problem
		}
	}
	feeds, err := json.Marshal(req.Feeds)
	if err != nil {
		return api.ErrCapacity("encode feeds")
	}
	var install state.CommitChangesInstall
	if database.ID != "" {
		install = func(ctx context.Context, sourceID string, preserveLogin bool, captureID string) ([]byte, error) {
			blob, problem := s.installManagedPostgresChanges(ctx, acct, database, sourceID, req.Feeds, preserveLogin, req.RestoreSourceID != "", captureID)
			if problem != nil {
				return nil, problem
			}
			return blob, nil
		}
	}
	err = store.ConfigureCommitChangesSource(ctx, acct.ID, app.ID, postgresChangesSourceName(app), state.CommitChangesConfig{
		QueueName: req.QueueName, Feeds: feeds, ManagedDatabaseID: database.ID,
		PollIntervalMS: int(req.PollInterval().Milliseconds()), RestoreSourceID: req.RestoreSourceID,
		DeploymentID: deploymentID,
	}, install)
	var problem *api.Problem
	switch {
	case errors.As(err, &problem):
		return problem
	case errors.Is(err, state.ErrCommitChangesDeploymentStale):
		return postgresChangesStaleDeploymentProblem()
	case errors.Is(err, state.ErrCommitChangesDatabaseReplacement):
		return api.NewProblem(http.StatusConflict, "postgres_changes_database_replacement", "Postgres Changes database is fixed",
			"create a source on another app for the new database and drain the original database first")
	case errors.Is(err, state.ErrConflict) && req.RestoreSourceID != "":
		return api.NewProblem(http.StatusConflict, "postgres_changes_restore_conflict", "Cannot restore Postgres Changes source",
			"use a source from a purged app in this account with the same database and an app without a Postgres Changes source")
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, "postgres_changes_conflict", "Postgres changes conflict",
			"this app or source name already has a conflicting Commit source")
	case err != nil:
		return api.ErrCapacity("save postgres changes")
	}
	return nil
}

// stageSourcePostgresChanges validates a pushed gregale.yaml's
// postgres_changes block before the deployment is queued, so a bad block
// fails the deploy without writing anything. As with `gregale deploy`, an
// account the feature is not released to, or a plan without queues, skips
// the block. A database you run still needs `gregale postgres-changes
// install` once, because its owner URL never leaves your machine.
func (s *server) stageSourcePostgresChanges(ctx context.Context, acct state.Account, spec *gregalemanifest.PostgresChangesSpec) (*api.PutPostgresChangesRequest, *api.Problem) {
	if spec == nil {
		return nil, nil
	}
	if _, ok := s.store.(state.CommitChangesStore); !ok {
		return nil, api.ErrCapacity("postgres changes store unavailable")
	}
	req, err := spec.Request()
	if err == nil {
		err = req.Validate()
	}
	if err != nil {
		return nil, api.ErrValidation("postgres_changes: " + err.Error())
	}
	if req.Database != "" {
		_, db, problem := s.postgresChangesDatabase(ctx, acct, req.Database)
		if problem != nil {
			return nil, problem
		}
		req.Database = db.ID
	}
	return &req, nil
}

// postgresChangesDatabase resolves a managed database the account owns, by
// name or ID, under the same ownership scope as manifest dependencies.
func (s *server) postgresChangesDatabase(ctx context.Context, acct state.Account, reference string) (context.Context, managedpostgres.Database, *api.Problem) {
	if s.managedPostgres == nil {
		return ctx, managedpostgres.Database{}, api.ErrCapacity("managed PostgreSQL unavailable")
	}
	if managedpostgres.Organization(ctx) == "" {
		org, err := s.store.OrgByPersonalAccount(ctx, acct.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return ctx, managedpostgres.Database{}, api.ErrCapacity("could not resolve database ownership")
		}
		ctx = managedpostgres.WithOwnership(ctx, org.ID, acct.ID)
	}
	databases, err := s.managedPostgres.List(ctx, acct.ID)
	if err != nil {
		return ctx, managedpostgres.Database{}, managedPostgresManifestProblem(err, "could not list managed PostgreSQL databases")
	}
	database, err := resolveManagedPostgresDatabaseRecord(databases, reference)
	if err != nil {
		return ctx, managedpostgres.Database{}, api.ErrValidation(err.Error())
	}
	return ctx, database, nil
}

// installManagedPostgresChanges installs capture as the customer schema owner.
// Seal any replacement login before committing the customer transaction.
func (s *server) installManagedPostgresChanges(ctx context.Context, acct state.Account, database managedpostgres.Database, sourceID string, feeds []api.PostgresChangeFeed, preserveLogin, restore bool, captureID string) ([]byte, *api.Problem) {
	var password string
	if !preserveLogin {
		var err error
		password, err = commitwork.NewRelayPassword()
		if err != nil {
			return nil, api.ErrCapacity("generate relay credential")
		}
	}
	var blob []byte
	var installErr error
	err := s.managedPostgres.WithChangeCapture(ctx, acct.ID, database.ID, func(session managedpostgres.CaptureSession) (outcome error) {
		providerLogin := !preserveLogin && session.Logins != nil
		if providerLogin {
			drop, err := createCaptureLogin(ctx, session.Logins, sourceID, password)
			if err != nil {
				return err
			}
			defer func() { drop(outcome) }()
		}
		tx, err := session.Conn.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		res, err := commitwork.InstallChanges(ctx, tx, commitwork.ChangesInstall{
			SourceID: sourceID, Feeds: feeds, RelayPassword: password, PreserveRelayPassword: preserveLogin || providerLogin,
			SchemaOwner: session.SchemaOwner, RequireBoundSource: restore, CaptureID: captureID,
		})
		if err != nil {
			installErr = err
			return err
		}
		if !preserveLogin {
			cfg := session.Conn.Config()
			relayURL, err := commitwork.ChangesRelayURL(cfg.Host, cfg.Port, cfg.Database, res.RelayRole, password)
			if err != nil {
				return err
			}
			var problem *api.Problem
			blob, problem = sealPostgresChangesCredential(sourceID, relayURL)
			if problem != nil {
				return problem
			}
		}
		return tx.Commit(ctx)
	})
	if problem := postgresChangesInstallProblem(err, installErr); problem != nil {
		return nil, problem
	}
	return blob, nil
}

// createCaptureLogin creates the relay's login through the provider. The
// login is outside the customer's transaction, so the caller hands the
// install's outcome to the returned function, which drops it after a failure.
func createCaptureLogin(ctx context.Context, logins managedpostgres.CaptureLogins, sourceID, password string) (func(error), error) {
	role, err := commitwork.ChangesRelayRole(sourceID)
	if err != nil {
		return nil, err
	}
	drop := func(err error) {
		if err != nil {
			_ = logins.DropCaptureLogin(context.WithoutCancel(ctx), role)
		}
	}
	if err := logins.SetCaptureLogin(ctx, role, password); err != nil {
		drop(err)
		return nil, err
	}
	return drop, nil
}

func postgresChangesInstallProblem(err, installErr error) *api.Problem {
	var problem *api.Problem
	switch {
	case errors.As(err, &problem):
		return problem
	case errors.Is(installErr, commitwork.ErrDatabaseBound):
		return api.NewProblem(http.StatusConflict, "postgres_changes_database_bound", "Database already bound",
			"this database already feeds another app's Postgres changes or Commit source")
	case errors.Is(installErr, commitwork.ErrChangesBindingMissing):
		return api.NewProblem(http.StatusConflict, "postgres_changes_binding_missing", "Original database binding required",
			"restore using the managed database that still holds the original Commit source binding")
	case installErr != nil:
		// The database's own refusal (a missing table, a primary key that
		// is not allowlisted) is about the customer's schema.
		return api.NewProblem(http.StatusUnprocessableEntity, "postgres_changes_install_failed", "Install failed", installErr.Error())
	case err != nil:
		return managedPostgresManifestProblem(err, "could not install Postgres change capture")
	}
	return nil
}

func sealPostgresChangesCredential(sourceID, raw string) ([]byte, *api.Problem) {
	recipients, err := commitConnectionRecipients()
	if err != nil {
		return nil, api.ErrCapacity("credential encryption unavailable")
	}
	blob, err := commitwork.SealConnectionTo(recipients, sourceID, raw)
	if err != nil {
		return nil, api.ErrCapacity("seal relay credential")
	}
	return blob, nil
}

func (s *server) getPostgresChanges(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if _, ok := s.postgresChangesStore(w, acct, app); !ok {
		return
	}
	s.writePostgresChanges(w, r, acct, app, http.StatusOK)
}

func (s *server) writePostgresChanges(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, status int) {
	store, ok := s.store.(state.CommitChangesStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("postgres changes store unavailable"))
		return
	}
	src, cfg, err := store.CommitChangesSourceForApp(r.Context(), acct.ID, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "postgres_changes_not_found", "No Postgres changes",
			"this app does not capture Postgres changes"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("read postgres changes"))
		return
	}
	role, _ := commitwork.ChangesRelayRole(src.ID)
	resp := api.PostgresChangesResponse{
		SourceID: src.ID, QueueName: cfg.QueueName, Managed: cfg.ManagedDatabaseID != "",
		PollIntervalSeconds: cfg.PollIntervalMS / 1000, Enabled: src.Enabled, Connected: cfg.Connected,
		RelayRole: role, RelayStatus: src.RelayStatus, LastCheckedAt: src.LastCheckedAt,
		PendingEvents: src.PendingEvents, BlockedEvents: src.BlockedEvents, OldestPendingAt: src.OldestPendingAt,
	}
	if err := json.Unmarshal(cfg.Feeds, &resp.Feeds); err != nil {
		api.WriteProblem(w, api.ErrCapacity("decode feeds"))
		return
	}
	if resp.Managed && s.managedPostgres != nil {
		if database, err := s.managedPostgres.Get(r.Context(), acct.ID, cfg.ManagedDatabaseID); err == nil {
			resp.Database = database.Name
		}
	}
	if cfg.PendingInstall != nil {
		pending := cfg.PendingInstall
		resp.PendingInstall = &api.PostgresChangesPendingInstall{
			CaptureID: pending.CaptureID, DeploymentID: pending.DeploymentID, QueueName: pending.QueueName, PollIntervalSeconds: pending.PollIntervalMS / 1000,
		}
		if err := json.Unmarshal(pending.Feeds, &resp.PendingInstall.Feeds); err != nil {
			api.WriteProblem(w, api.ErrCapacity("read pending postgres changes"))
			return
		}
	}
	resp.CaptureID = cfg.CaptureID
	if resp.DeliveryIssue, err = postgresChangesDeliveryIssue(r.Context(), store, src, app.ID, cfg); err != nil {
		api.WriteProblem(w, api.ErrCapacity("read postgres changes consumer"))
		return
	}
	writeJSON(w, status, resp)
}

// postgresChangesDeliveryIssue reports a source whose app has no consumer for
// its queue: its changes are captured, but wait in the customer's database.
// A paused source delivers nothing anyway.
func postgresChangesDeliveryIssue(ctx context.Context, store state.CommitChangesStore, src state.CommitSource, appID string, cfg state.CommitChangesConfig) (*api.PostgresChangesDeliveryIssue, error) {
	if !src.Enabled && cfg.PendingInstall == nil {
		return nil, nil
	}
	bound, err := store.CommitChangesQueueBound(ctx, src.AccountID, appID, cfg.QueueName)
	if err != nil || bound {
		return nil, err
	}
	return &api.PostgresChangesDeliveryIssue{
		Code: api.PostgresChangesQueueConsumerMissing,
		Message: "This app has no enabled consumer for queue " + cfg.QueueName + ", so captured changes wait in your database. " +
			"Add a consumer for the queue to the app and deploy it, or enable the existing one; waiting changes are then delivered.",
	}, nil
}

// putPostgresChangesConnection stores the relay login a BYO install created.
// Only the source's relay role is accepted, so an owner credential pasted by
// mistake is refused rather than stored.
func (s *server) putPostgresChangesConnection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.postgresChangesStore(w, acct, app)
	if !ok {
		return
	}
	src, cfg, err := store.CommitChangesSourceForApp(r.Context(), acct.ID, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "postgres_changes_not_found", "No Postgres changes",
			"declare the app's Postgres changes before connecting a database"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("read postgres changes"))
		return
	}
	if cfg.ManagedDatabaseID != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "postgres_changes_managed", "Managed database",
			"Gregale connects managed databases itself"))
		return
	}
	var req struct {
		Connection string `json:"connection_url"`
		CaptureID  string `json:"capture_id"`
	}
	if !decodeJSONLimit(w, r, &req, 10<<10) {
		return
	}
	var activationID uuid.UUID
	if req.CaptureID != "" {
		var err error
		activationID, err = uuid.Parse(req.CaptureID)
		if err != nil || activationID == uuid.Nil {
			api.WriteProblem(w, api.ErrValidation("capture_id must be a nonzero UUID"))
			return
		}
	}
	var blob []byte
	if req.Connection != "" || activationID == uuid.Nil {
		if err := commitwork.ValidateConnection(req.Connection); err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
		role, _ := commitwork.ChangesRelayRole(src.ID)
		if u, err := url.Parse(req.Connection); err != nil || u.User.Username() != role {
			api.WriteProblem(w, api.ErrValidation("connection_url must log in as "+role+", the relay role built by the installer"))
			return
		}
		var problem *api.Problem
		blob, problem = sealPostgresChangesCredential(src.ID, req.Connection)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if activationID != uuid.Nil {
		err = store.CompleteCommitChangesInstall(r.Context(), acct.ID, src.ID, activationID.String(), blob)
	} else {
		err = store.SetCommitSourceConnection(r.Context(), acct.ID, src.ID, blob)
	}
	if errors.Is(err, state.ErrCommitChangesDeploymentStale) {
		api.WriteProblem(w, postgresChangesStaleDeploymentProblem())
		return
	}
	if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "postgres_changes_install_changed", "Postgres Changes installation changed",
			"read the pending installation and retry with a current Gregale CLI"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("store relay credential"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// deletePostgresChanges pauses the app's capture. On a managed database it
// also drops the capture triggers and the relay login; on a database you run,
// `gregale postgres-changes uninstall` does that.
func (s *server) deletePostgresChanges(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.postgresChangesStore(w, acct, app)
	if !ok {
		return
	}
	deployment, problem := postgresChangesDeploymentQuery(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.applyDeploymentPostgresChanges(r.Context(), store, acct, app, deployment, nil); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func postgresChangesDeploymentQuery(r *http.Request) (string, *api.Problem) {
	deployment := r.URL.Query().Get("deployment_id")
	if deployment != "" {
		id, err := uuid.Parse(deployment)
		if err != nil || id == uuid.Nil {
			return "", api.ErrValidation("deployment_id must be a nonzero UUID")
		}
		return id.String(), nil
	}
	return "", nil
}

func postgresChangesStaleDeploymentProblem() *api.Problem {
	return api.NewProblem(http.StatusConflict, "postgres_changes_deployment_stale", "Deployment is no longer current",
		"apply Postgres Changes through the current production deployment")
}

// removeCapture removes a source's capture and its relay login. An install
// reservation can exist even if the database rejected it because another
// source owns capture: that source's capture is left alone.
func removeCapture(ctx context.Context, session managedpostgres.CaptureSession, source string) error {
	tx, err := session.Conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	remove := commitwork.RemoveChanges
	if session.Logins != nil {
		remove = commitwork.RemoveChangesKeepingLogin
	}
	switch _, err = remove(ctx, tx, source, session.SchemaOwner); {
	case errors.Is(err, commitwork.ErrDatabaseBound):
		err = tx.Rollback(ctx)
	case err == nil:
		err = tx.Commit(ctx)
	}
	if err != nil || session.Logins == nil {
		return err
	}
	role, err := commitwork.ChangesRelayRole(source)
	if err != nil {
		return err
	}
	return session.Logins.DropCaptureLogin(ctx, role)
}

func (s *server) removePostgresChanges(ctx context.Context, store state.CommitChangesStore, acct state.Account, app state.App, deployment string) *api.Problem {
	remove := func(ctx context.Context, source, database string) error {
		if s.managedPostgres == nil {
			return api.ErrCapacity("paused, but managed Postgres is unavailable; retry uninstall")
		}
		if managedpostgres.Organization(ctx) == "" {
			if org, err := s.store.OrgByPersonalAccount(ctx, acct.ID); err == nil {
				ctx = managedpostgres.WithOwnership(ctx, org.ID, acct.ID)
			}
		}
		err := s.managedPostgres.WithChangeCapture(ctx, acct.ID, database, func(session managedpostgres.CaptureSession) error {
			return removeCapture(ctx, session, source)
		})
		if err != nil && !errors.Is(err, managedpostgres.ErrNotFound) {
			return managedPostgresManifestProblem(err, "paused, but could not remove capture from the database; retry")
		}
		return nil
	}
	var err error
	if deployment == "" {
		err = store.UninstallCommitChangesSource(ctx, acct.ID, app.ID, remove)
	} else {
		err = store.ReconcileMissingCommitChanges(ctx, acct.ID, app.ID, deployment, remove)
	}
	var problem *api.Problem
	switch {
	case errors.As(err, &problem):
		return problem
	case errors.Is(err, state.ErrCommitChangesDeploymentStale):
		return postgresChangesStaleDeploymentProblem()
	case err != nil:
		return api.ErrCapacity("uninstall postgres changes")
	default:
		return nil
	}
}
