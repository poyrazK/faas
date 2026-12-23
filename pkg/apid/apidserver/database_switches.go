package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/databaseswitch"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/releasemetrics"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

// Rollbacks that restore the database (ADR-20261023181931).

func (s *server) databaseSwitchStore() (state.DatabaseSwitchStore, bool) {
	store, ok := s.store.(state.DatabaseSwitchStore)
	return store, ok
}

// databaseSwitchDrain reads drain evidence from the store; tests on the
// in-memory store set databaseSwitchDrainOverride.
func (s *server) databaseSwitchDrain() (state.DatabaseSwitchDrainStore, bool) {
	if s.databaseSwitchDrainOverride != nil {
		return s.databaseSwitchDrainOverride, true
	}
	drain, ok := s.store.(state.DatabaseSwitchDrainStore)
	return drain, ok
}

// databaseSwitchWorker is nil when the store or managed PostgreSQL cannot
// run switches.
func (s *server) databaseSwitchWorker() *databaseswitch.Worker {
	switches, ok := s.databaseSwitchStore()
	drain, drainOK := s.databaseSwitchDrain()
	releases, releaseOK := s.store.(databaseswitch.Releases)
	if !ok || !drainOK || !releaseOK || s.managedPostgres == nil || s.managedPostgresCutovers == nil {
		return nil
	}
	return &databaseswitch.Worker{
		Store: switches, Drain: drain, Databases: s.managedPostgres, Cutovers: s.managedPostgresCutovers, Releases: releases,
		MigrationTargets: s.managedPostgres,
		InvalidateSnapshots: func(ctx context.Context, appID string) error {
			_, err := state.InvalidateAppSnapshots(ctx, s.store, appID)
			return err
		},
		AppChanged:     func(ctx context.Context, appID string) { _ = s.notif.Notify(ctx, db.NotifyAppChanged, appID) },
		Ownership:      s.databaseSwitchOwnership,
		Observe:        s.observeDatabaseSwitch,
		Report:         s.reportDatabaseSwitchTick,
		ReleaseGuard:   s.databaseSwitchReleaseGuard,
		PromoteRelease: s.databaseSwitchPromoteRelease,
		CheckHealth:    s.databaseSwitchHealth,
		Log:            s.log,
	}
}

// databaseSwitchPromoteRelease retains enforced binding checks on the
// database switch's code change and on its compensating code change. These
// checks cover the currently published bindings; the cutover separately
// verifies every replacement credential before it publishes the copy.
func (s *server) databaseSwitchPromoteRelease(ctx context.Context, sw state.DatabaseSwitch, id string) error {
	app, err := s.store.AppByID(ctx, sw.AppID)
	if err != nil {
		return err
	}
	account, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return err
	}
	deployment, err := s.store.DeploymentByID(ctx, id)
	if err != nil {
		return err
	}
	if deployment.Status == state.DeploySnapshotting && deployment.TrafficPercent == 0 {
		markers, ok := s.store.(state.RollbackPreparedStore)
		if !ok {
			return fmt.Errorf("prepared database rollback marker is unavailable")
		}
		prepared, err := markers.DeploymentRollbackPrepared(ctx, id)
		if err != nil {
			return err
		}
		if !prepared {
			return state.ErrNoRollbackTarget
		}
		ctx = context.WithValue(ctx, preparedBindingRollbackKey{}, id)
	}
	ctx = context.WithValue(ctx, bindingReleaseWorkerReadsKey{}, true)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		return err
	}
	observations, problem := s.serviceRecipientBindingObservation(r, account, app, deployment)
	if problem != nil {
		return fmt.Errorf("database rollback binding check: %s", problem.Code)
	}
	problem, err = s.withBindingReleaseObservations(r, account, app, observations, func(writeCtx context.Context) error {
		if sw.LeaseToken != "" {
			writeCtx = state.WithDatabaseSwitchLease(writeCtx, sw)
		}
		return s.store.MarkDeploymentLive(state.WithPreparedRollbackPromotion(writeCtx), id)
	})
	if problem != nil {
		return fmt.Errorf("database rollback binding check: %s", problem.Code)
	}
	return err
}

// databaseSwitchReleaseGuard holds a switch's rollback target, just before
// it goes live, to the guards its rollback met when requested
// (rollbackTargetApprovalProblem). It returns why the target may not go live
// now, or "". An unreadable guard returns an error so the worker retries.
func (s *server) databaseSwitchReleaseGuard(ctx context.Context, sw state.DatabaseSwitch) (string, error) {
	app, err := s.store.AppByID(ctx, sw.AppID)
	if err != nil {
		return "", fmt.Errorf("read database switch app: %w", err)
	}
	target, err := s.store.DeploymentByID(ctx, sw.TargetDeploymentID)
	if err != nil {
		return "", fmt.Errorf("read database switch target: %w", err)
	}
	if p := s.rollbackTargetApprovalProblem(ctx, app, target); p != nil {
		if p.Status >= http.StatusInternalServerError {
			return "", fmt.Errorf("check database switch release: %s", p.Code)
		}
		return "The rollback target may no longer go live: " + p.Detail, nil
	}
	return "", nil
}

// databaseSwitchOwnership scopes a switch's managed PostgreSQL calls to the
// app's organization, as appaccess does for the request that started it, so
// the restore is admitted and counted against the organization's plan, not
// the creator's personal one.
func (s *server) databaseSwitchOwnership(ctx context.Context, sw state.DatabaseSwitch) (context.Context, error) {
	app, err := s.store.AppByID(ctx, sw.AppID)
	if err != nil {
		return ctx, err
	}
	if app.OrgID == "" {
		return ctx, nil
	}
	owner, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return ctx, err
	}
	return managedpostgres.WithOwnership(ctx, app.OrgID, owner.ResourceOwnerID()), nil
}

// runDatabaseSwitchWorker advances switches. Concurrent apid processes are
// safe: each switch is leased before a step.
func (s *server) runDatabaseSwitchWorker(ctx context.Context) {
	worker := s.databaseSwitchWorker()
	if worker == nil {
		return
	}
	worker.Run(ctx)
}

// startDatabaseSwitch records a rollback that restores the database instead
// of preparing a plain rollback. The plan's checks have passed; the switch
// performs the code rollback while the app is fenced.
func (s *server) startDatabaseSwitch(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, req api.RollbackRequest) {
	ctx := r.Context()
	if req.ExpectedCurrentDeploymentID != nil {
		api.WriteProblem(w, api.ErrValidation("restore_databases cannot be combined with expected_current_deployment_id; the switch checks the live release itself"))
		return
	}
	switches, ok := s.databaseSwitchStore()
	if !ok || s.databaseSwitchWorker() == nil || s.managedPostgresBindings == nil {
		api.WriteProblem(w, api.ErrDatabaseSwitchUnavailable("Managed PostgreSQL is not configured on this platform.", ""))
		return
	}
	if !s.databaseSwitchCanVerify(w, r, app) {
		return
	}
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesManagedPostgresManageSurface) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"restore_databases restores and rebinds a managed PostgreSQL database; the key needs the postgres:manage scope as well"))
		return
	}
	// A switch creates a billable restored database, as
	// POST /v1/postgres/databases/{id}/restore does, so it asks the same of
	// the caller.
	if !actorAccount(r, acct).EmailVerified() {
		api.WriteProblem(w, api.ErrEmailVerificationRequired())
		return
	}
	// A retry may see the first switch's own provisioning row. Report the
	// running operation rather than a collision with the restore name.
	if latest, err := switches.ListDatabaseSwitches(ctx, acct.ID, app.ID, false, 1); err == nil && len(latest) > 0 && !state.DatabaseSwitchTerminal(latest[0].Phase) {
		api.WriteProblem(w, databaseSwitchCreateProblem(app, state.ErrConflict))
		return
	}
	plan, problem := s.planRollback(r, acct, app, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// A rollback that restores databases cannot be held yet: in a protected
	// environment it needs an owner or admin (ADR-20261205155648).
	if p := s.rollbackRefusalFor(ctx, app, plan.target, plan.current.ID, "a rollback that restores databases"); p != nil {
		api.WriteProblem(w, p)
		return
	}
	if split, ok := s.trafficSplitEarlierRelease(ctx, app.ID, plan.target.Scope); ok {
		api.WriteProblem(w, rollbackDuringTrafficSplitProblem(app.Slug, split))
		return
	}
	restore, problem := s.planRollbackDatabaseRestore(ctx, acct, app, plan)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// At quota the request now buys capacity that previously would have
	// been refused. Require explicit review of that change even in scripts.
	if !req.AcknowledgeReleases || restore.preview.CapacityMode == "replacement" && req.RestorePlanHash == nil {
		api.WriteProblem(w, restore.confirmationProblem())
		return
	}
	if req.RestorePlanHash != nil && *req.RestorePlanHash != restore.preview.RestorePlanHash {
		api.WriteProblem(w, restorePlanChangedProblem())
		return
	}
	sw := restore.intent
	policy := api.DefaultDatabaseSwitchHealthPolicy()
	if req.HealthPolicy != nil {
		policy = *req.HealthPolicy
	}
	sw.Verification = &api.DatabaseSwitchVerification{Policy: policy}
	sw.RequestedBy = releaseApprovalActorLabel(r, acct)
	sw.CreatedAt = time.Now().UTC()
	created, err := s.managedPostgres.ReserveSwitch(ctx, switches, sw, restore.check, restore.preview.RestorePlanHash, restore.reviewHash)
	if errors.Is(err, state.ErrDatabaseSwitchReviewChanged) {
		api.WriteProblem(w, restorePlanChangedProblem())
		return
	}
	if errors.Is(err, managedpostgres.ErrConflict) || errors.Is(err, managedpostgres.ErrNotFound) || errors.Is(err, managedpostgres.ErrQuotaExceeded) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeRestorePlanChanged, "Database restore plan changed",
			"The source, target or recovery capacity changed during approval. Review a new preview."))
		return
	}
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeDatabaseSwitchInProgress, "Database switch in progress",
			"This app already has a database switch that has not finished.").
			WithHint(fmt.Sprintf("Follow it with gregale rollback switches %s, or cancel it before it starts switching.", app.Slug)))
		return
	}
	if errors.Is(err, state.ErrDatabaseSwitchesActive) {
		api.WriteProblem(w, api.ErrDatabaseSwitchesActive(api.DatabaseSwitchesActivePerAccount))
		return
	}
	if err != nil {
		api.WriteProblem(w, customerCapacityProblem(s.log, "record database switch", "Rollback temporarily unavailable",
			"Gregale could not record the database switch.", "Retry the request in a moment; if it continues, contact support.", err))
		return
	}
	s.recordDatabaseSwitchRequested(ctx, r, acct, app, plan, created, restore.preview)
	response := s.deploymentResponse(ctx, plan.target, app)
	view := s.databaseSwitchView(ctx, created)
	response.DatabaseSwitch = &view
	writeJSON(w, http.StatusAccepted, response)
}

type rollbackDatabaseRestore struct {
	intent     state.DatabaseSwitch
	preview    api.RollbackDatabaseRestorePreview
	check      managedpostgres.SwitchRestorePlan
	reviewHash string
}

func restorePlanChangedProblem() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeRestorePlanChanged, "Database restore plan changed",
		"The releases, migration history, database or verified recovery status changed after review. No switch was started.").
		WithHint("Review the current restore plan and confirm it again.")
}

func rollbackSourceGrace() time.Duration {
	d, err := time.ParseDuration(os.Getenv("FAAS_MANAGED_POSTGRES_ROLLBACK_GRACE"))
	if err != nil || d < time.Second || d > 30*24*time.Hour {
		return 0
	}
	return d
}

// planRollbackDatabaseRestore checks and describes the copy a rollback needs.
// The caller records the switch if it is starting a rollback.
func (s *server) planRollbackDatabaseRestore(ctx context.Context, acct state.Account, app state.App, plan rollbackPlan) (rollbackDatabaseRestore, *api.Problem) {
	reviewStore, ok := s.store.(state.ReservedDatabaseSwitchStore)
	if !ok {
		return rollbackDatabaseRestore{}, api.ErrDatabaseSwitchUnavailable("This platform cannot reserve recovery capacity.", "")
	}
	runs, err := reviewStore.DatabaseSwitchReleaseRuns(ctx, app.ID, plan.target.ID, plan.target.Scope)
	if errors.Is(err, state.ErrRollbackTargetDatabaseRestored) {
		return rollbackDatabaseRestore{}, restorePlanChangedProblem()
	}
	if err != nil {
		return rollbackDatabaseRestore{}, customerCapacityProblem(s.log, "list releases a database switch undoes", "Rollback temporarily unavailable",
			"Gregale could not list the release commands this rollback would undo.", "Retry the request in a moment.", err)
	}
	if len(runs) == 0 {
		return rollbackDatabaseRestore{}, api.ErrDatabaseSwitchUnavailable(
			"Neither this rollback nor the release that replaced its target ran a release command, so there is nothing to restore.", "Roll back without restore_databases.")
	}
	databases, err := s.releaseMigrationDatabases(ctx, acct, app, plan.target.Scope)
	if err != nil {
		return rollbackDatabaseRestore{}, customerCapacityProblem(s.log, "list release migration databases", "Rollback temporarily unavailable",
			"Gregale could not list the databases the release commands migrate.", "Retry the request in a moment.", err)
	}
	switch {
	case len(databases) == 0:
		return rollbackDatabaseRestore{}, api.ErrDatabaseSwitchUnavailable(
			"No managed PostgreSQL database receives this scope's migration binding, so Gregale cannot restore what the release commands changed.",
			"Restore your database yourself, then roll back with acknowledge_releases.")
	case len(databases) > 1:
		return rollbackDatabaseRestore{}, api.ErrDatabaseSwitchUnavailable(
			fmt.Sprintf("The release commands can migrate %d managed databases; a switch restores one.", len(databases)),
			"Restore each database with gregale postgres restore, then roll back with acknowledge_releases.")
	}
	if problem := s.checkRecordedMigrationDatabases(ctx, databases[0], runs); problem != nil {
		return rollbackDatabaseRestore{}, problem
	}
	point, name := release.SwitchRestore(runs, databases[0])
	check, err := s.managedPostgres.PreviewSwitchRestore(ctx, acct.ID, databases[0].ID, name, point)
	if err != nil {
		return rollbackDatabaseRestore{}, s.switchRestoreProblem(check, name, point, err)
	}
	source := check.Source
	if check.ReusedDatabaseID != "" {
		// An existing copy needs no new restore, but cutover still requires
		// a ready source and an unbound target.
		if source.State != managedpostgres.StateReady || source.ProviderResourceID == "" {
			return rollbackDatabaseRestore{}, api.ErrDatabaseSwitchUnavailable("The source database is not ready for a switch.", "Wait for it to become ready and retry.")
		}
		bindings, err := s.managedPostgresBindings.List(ctx, acct.ID, check.ReusedDatabaseID)
		if err != nil {
			return rollbackDatabaseRestore{}, customerCapacityProblem(s.log, "check existing restore bindings", "Rollback temporarily unavailable",
				"Gregale could not check the existing copy's bindings.", "Retry the request in a moment.", err)
		}
		for _, binding := range bindings {
			if binding.State != managedpostgres.BindingStateDeleted {
				return rollbackDatabaseRestore{}, api.ErrDatabaseSwitchUnavailable(
					fmt.Sprintf("The existing copy %s is already bound to an app.", name), "Review its bindings before retrying the switch.")
			}
		}
	}
	limits, ok := api.ManagedPostgresLimitsFor(acct.Plan)
	if !ok || limits.DatabasesMax == 0 || !managedPostgresPlanAllows(limits, source.Spec) {
		return rollbackDatabaseRestore{}, api.ErrDatabaseSwitchUnavailable("The account's plan does not allow restoring this database.", "Upgrade the plan, or restore it another way.")
	}
	if err := s.managedPostgres.CheckSwitchCapacity(ctx, &check, rollbackSourceGrace()); err != nil {
		if errors.Is(err, managedpostgres.ErrQuotaExceeded) {
			return rollbackDatabaseRestore{}, api.NewProblem(http.StatusForbidden, "managed_postgres_quota_exceeded", "Managed PostgreSQL quota exceeded",
				fmt.Sprintf("A replacement is unavailable. The account has %d of %d databases.", check.Used, check.Limit)).
				WithLimit(int64(check.Limit), check.Used).WithHint("Check for a pending restore or replacement and free capacity before retrying.")
		}
		return rollbackDatabaseRestore{}, customerCapacityProblem(s.log, "check recovery capacity", "Rollback temporarily unavailable",
			"Gregale could not verify permanent recovery capacity.", "Retry the preview.", err)
	}
	undone := make([]string, 0, len(runs))
	for _, run := range runs {
		if !slices.Contains(undone, run.DeploymentID) {
			undone = append(undone, run.DeploymentID)
		}
	}
	intent := state.DatabaseSwitch{AccountID: acct.ID, AppID: app.ID, Scope: plan.target.Scope, FromDeploymentID: plan.current.ID,
		TargetDeploymentID: plan.target.ID, UndoneDeploymentIDs: undone, SourceDatabaseID: source.ID, TargetName: name,
		RestorePoint: point}
	preview, err := databaseRestorePreview(intent, check, runs)
	if err != nil {
		return rollbackDatabaseRestore{}, customerCapacityProblem(s.log, "prepare database restore review", "Rollback temporarily unavailable",
			"Gregale could not prepare the database restore plan.", "Retry the request in a moment.", err)
	}
	return rollbackDatabaseRestore{intent: intent, preview: preview, check: check, reviewHash: state.DatabaseSwitchReleaseReviewHash(runs)}, nil
}

// Only inputs recorded for the individual task can prove which database it
// received. The current binding still supplies the source for pre-capture tasks.
func (s *server) checkRecordedMigrationDatabases(ctx context.Context, source state.ReleaseDatabase, runs []state.ReleaseRun) *api.Problem {
	store, ok := s.store.(state.MigrationTaskPostgresStore)
	if !ok {
		return nil
	}
	sourceID, _ := uuid.Parse(source.ID)
	for _, run := range runs {
		bindings, err := store.MigrationTaskPostgresBindings(ctx, run.TaskID)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return customerCapacityProblem(s.log, "read historical migration binding", "Rollback temporarily unavailable",
				"Gregale could not read the database supplied to a historical release task.", "Retry the request in a moment.", err)
		}
		releaseRef := run.DeploymentID
		if revision := renderRevision(run.Revision); revision != "" {
			releaseRef = revision
		}
		if bindings == nil {
			return api.ErrDatabaseSwitchUnavailable(
				fmt.Sprintf("Gregale could not verify the migration database for a task on %s.", releaseRef),
				"Check the task and restore the affected database before rolling back with acknowledge_releases.")
		}
		if len(bindings) == 0 {
			return api.NewProblem(http.StatusConflict, "migration_database_changed", "Migration database differs from restore source",
				fmt.Sprintf("%s ran without a managed PostgreSQL migration binding. The current restore source is %s.", releaseRef, source.Name))
		}
		for _, key := range slices.Sorted(maps.Keys(bindings)) {
			binding := bindings[key]
			if sourceID != uuid.Nil && sourceID.String() == binding.DatabaseID {
				continue
			}
			name := binding.DatabaseName
			if name == "" {
				name = binding.DatabaseID
			}
			return api.NewProblem(http.StatusConflict, "migration_database_changed", "Migration database differs from restore source",
				fmt.Sprintf("%s received %s through %s. The current restore source is %s.", releaseRef, name, key, source.Name)).
				WithHint("Review the recorded binding in the release diff before choosing a database to restore.")
		}
	}
	return nil
}

// databaseSwitchRoom refuses a switch whose restored copy would not fit
// inside the plan's database limit, before anything changes. The copy
// becomes the app's database, so it cannot take the restore slot: the
// slot's end would revoke its bindings (ADR-20261031123259). The worker's
// restore refuses the slot as well, for a limit reached after this check.
func (s *server) databaseSwitchRoom(ctx context.Context, acct state.Account) *api.Problem {
	used, limit, err := s.managedPostgres.DatabaseRoom(ctx, acct.ID)
	switch {
	case errors.Is(err, managedpostgres.ErrUnsupported):
		return nil
	case errors.Is(err, managedpostgres.ErrQuotaExceeded):
		return api.ErrDatabaseSwitchUnavailable("The account's plan does not allow restoring this database.", "Upgrade the plan, or restore it another way.")
	case err != nil:
		return customerCapacityProblem(s.log, "count managed databases", "Rollback temporarily unavailable",
			"Gregale could not count the account's managed databases.", "Retry the request in a moment.", err)
	case used < int64(limit):
		return nil
	}
	return databaseSwitchQuotaProblem(used, limit)
}

func databaseSwitchQuotaProblem(used int64, limit int) *api.Problem {
	return api.NewProblem(http.StatusForbidden, "managed_postgres_quota_exceeded", "Managed PostgreSQL quota exceeded",
		fmt.Sprintf("A database switch needs room for the restored copy, which becomes the app's database and so cannot use the restore slot; the account has %d of %d databases.", used, limit)).
		WithLimit(int64(limit), used).
		WithHint("Delete a database you no longer need or upgrade the plan, then try again; or restore the database with gregale postgres restore and attach the copy yourself.").
		WithDocs("https://gregale.dev/docs/plans")
}

// releaseMigrationDatabases lists the managed databases whose migration
// binding reaches the app scope (ADR-1448). The PostgreSQL store answers in
// one query; other stores are read through the binding service.
func (s *server) releaseMigrationDatabases(ctx context.Context, acct state.Account, app state.App, scope string) ([]state.ReleaseDatabase, error) {
	if catalog, ok := s.store.(state.ReleaseMigrationDatabaseStore); ok {
		return catalog.ReleaseMigrationDatabases(ctx, app.ID, scope)
	}
	if scope == "" {
		scope = state.DefaultEnvScope
	}
	databases, err := s.managedPostgres.List(ctx, acct.ID)
	if err != nil {
		return nil, err
	}
	var out []state.ReleaseDatabase
	for _, database := range databases {
		bindings, err := s.managedPostgresBindings.List(ctx, acct.ID, database.ID)
		if err != nil {
			return nil, err
		}
		for _, b := range bindings {
			if b.AppID == app.ID && b.Scope == scope && b.Access == managedpostgres.CredentialMigration && b.State != managedpostgres.BindingStateDeleted {
				out = append(out, state.ReleaseDatabase{ID: database.ID, Name: database.Name})
				break
			}
		}
	}
	return out, nil
}

func (s *server) databaseSwitchView(ctx context.Context, sw state.DatabaseSwitch) api.DatabaseSwitch {
	view := databaseswitch.View(sw, func(id string) int {
		d, err := s.store.DeploymentByID(ctx, id)
		if err != nil {
			return 0
		}
		return d.Revision
	})
	if s.managedPostgres != nil {
		if source, err := s.managedPostgres.Get(ctx, sw.AccountID, sw.SourceDatabaseID); err == nil {
			view.SourceDatabaseName = source.Name
		}
	}
	return view
}

func (s *server) migrationDatabaseSwitchView(ctx context.Context, sw state.DatabaseSwitch) api.MigrationDatabaseSwitch {
	return api.MigrationDatabaseSwitch{DatabaseSwitch: s.databaseSwitchView(ctx, sw), MigrationOperationID: sw.MigrationOperationID}
}

func (s *server) writeDatabaseSwitch(w http.ResponseWriter, r *http.Request, status int, sw state.DatabaseSwitch) {
	if sw.MigrationOperationID != "" {
		writeJSON(w, status, s.migrationDatabaseSwitchView(r.Context(), sw))
		return
	}
	writeJSON(w, status, s.databaseSwitchView(r.Context(), sw))
}

func (s *server) listDatabaseSwitches(w http.ResponseWriter, r *http.Request, acct state.Account, migration bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if migration && !s.capabilityEnabledFor("database-rollbacks", acct, app) {
		writeMissingRoute(w, r)
		return
	}
	switches, ok := s.databaseSwitchStore()
	var rows []state.DatabaseSwitch
	if ok {
		var err error
		rows, err = switches.ListDatabaseSwitches(r.Context(), acct.ID, app.ID, migration, api.DatabaseSwitchListMax)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not list database switches"))
			return
		}
	}
	if migration {
		out := api.MigrationDatabaseSwitchList{Items: make([]api.MigrationDatabaseSwitch, 0, len(rows))}
		for _, sw := range rows {
			out.Items = append(out.Items, s.migrationDatabaseSwitchView(r.Context(), sw))
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	out := api.DatabaseSwitchList{Items: make([]api.DatabaseSwitch, 0, len(rows))}
	for _, sw := range rows {
		out.Items = append(out.Items, s.databaseSwitchView(r.Context(), sw))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) loadDatabaseSwitch(w http.ResponseWriter, r *http.Request, acct state.Account, migration bool) (state.App, state.DatabaseSwitch, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.App{}, state.DatabaseSwitch{}, false
	}
	if migration && !s.capabilityEnabledFor("database-rollbacks", acct, app) {
		writeMissingRoute(w, r)
		return state.App{}, state.DatabaseSwitch{}, false
	}
	switches, ok := s.databaseSwitchStore()
	if !ok {
		s.notFound(w, "no such database switch")
		return state.App{}, state.DatabaseSwitch{}, false
	}
	sw, err := switches.DatabaseSwitch(r.Context(), acct.ID, r.PathValue("id"))
	if errors.Is(err, state.ErrNotFound) || (err == nil && (sw.AppID != app.ID || (sw.MigrationOperationID != "") != migration)) {
		s.notFound(w, "no such database switch")
		return state.App{}, state.DatabaseSwitch{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read database switch"))
		return state.App{}, state.DatabaseSwitch{}, false
	}
	return app, sw, true
}

func (s *server) getDatabaseSwitch(w http.ResponseWriter, r *http.Request, acct state.Account, migration bool) {
	_, sw, ok := s.loadDatabaseSwitch(w, r, acct, migration)
	if !ok {
		return
	}
	s.writeDatabaseSwitch(w, r, http.StatusOK, sw)
}

// cancelDatabaseSwitch records a cancellation request; the worker unwinds the
// switch on its next step. A switch that started switching cannot be
// cancelled.
func (s *server) cancelDatabaseSwitch(w http.ResponseWriter, r *http.Request, acct state.Account, migration bool) {
	app, sw, ok := s.loadDatabaseSwitch(w, r, acct, migration)
	if !ok {
		return
	}
	// Cancelling changes what happens to a managed database, as starting
	// does, so it needs the same postgres:manage scope.
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesManagedPostgresManageSurface) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"cancelling a database switch needs the postgres:manage scope as well"))
		return
	}
	switches, _ := s.databaseSwitchStore()
	updated, err := switches.RequestDatabaseSwitchCancel(r.Context(), acct.ID, app.ID, sw.ID, time.Now().UTC())
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeDatabaseSwitchNotCancellable, "Database switch cannot be cancelled",
			fmt.Sprintf("The switch is %s; it can be cancelled only before it starts switching the release and the bindings.", updated.Phase)))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not cancel database switch"))
		return
	}
	s.audit.Emit(r.Context(), "app.database_switch_cancel_requested", &acct.ID, map[string]any{"app_id": app.ID, "switch_id": sw.ID})
	s.writeDatabaseSwitch(w, r, http.StatusAccepted, updated)
}

func (s *server) recordDatabaseSwitchRequested(ctx context.Context, r *http.Request, acct state.Account, app state.App, plan rollbackPlan, sw state.DatabaseSwitch, review api.RollbackDatabaseRestorePreview) {
	s.log.Info("app rollback with database switch requested", "app", app.ID, "from", plan.current.ID, "to", plan.target.ID,
		"switch", sw.ID, "source_database", sw.SourceDatabaseID, "restore_point", sw.RestorePoint)
	s.audit.Emit(ctx, "app.database_switch_requested", &acct.ID, map[string]any{
		"app_id": app.ID, "switch_id": sw.ID, "from": plan.current.ID, "to": plan.target.ID, "mode": plan.mode,
		"source_database_id": sw.SourceDatabaseID, "restore_point": sw.RestorePoint.Format(time.RFC3339),
		"target_database_id": sw.TargetDatabaseID, "capacity_mode": review.CapacityMode, "restore_plan_hash": review.RestorePlanHash,
		"undone_deployment_ids": sw.UndoneDeploymentIDs,
	})
	s.appendDatabaseSwitchAudit(ctx, sw, "requested")
	activity := state.OrgActivity{
		Kind: "deploy.rollback_requested", SourceType: "rollback.database_switch", SourceID: activitySourceID(r, sw.ID),
		Data: activityData(map[string]any{"from": plan.current.ID, "to": plan.target.ID, "mode": plan.mode, "phase": "database_switch_requested"}),
	}
	if targetID, err := uuid.Parse(plan.target.ID); err == nil {
		activity.DeploymentID = &targetID
	}
	s.recordAppActivity(ctx, r, acct, app, activity)
}

// observeDatabaseSwitch records the worker's steps in the audit log and on
// the deployment the switch rolls away from.
func (s *server) observeDatabaseSwitch(ctx context.Context, sw state.DatabaseSwitch, event databaseswitch.Event) {
	var verificationID, verificationCode string
	if sw.Verification != nil && sw.Verification.Current != nil {
		verificationID, verificationCode = sw.Verification.Current.ID, sw.Verification.Current.Code
	}
	s.audit.Emit(ctx, "app.database_switch_"+string(event), &sw.AccountID, map[string]any{
		"app_id": sw.AppID, "switch_id": sw.ID, "phase": databaseswitch.PublicPhase(sw), "failure_code": sw.FailureCode,
		"health_status": sw.HealthStatus, "verification_id": verificationID, "verification_code": verificationCode,
		"target_database_id": sw.TargetDatabaseID, "drain": sw.Drain,
	})
	s.appendDatabaseSwitchAudit(ctx, sw, string(event))
	switch event {
	case databaseswitch.EventCompleted, databaseswitch.EventHealthFailed, databaseswitch.EventRecheckPassed, databaseswitch.EventRecheckFailed:
		s.recordRollbackSwitchProof(ctx, sw)
	}
	switch event {
	case databaseswitch.EventCompleted, databaseswitch.EventHealthFailed, databaseswitch.EventRecheckFailed, databaseswitch.EventRecheckPassed, databaseswitch.EventCancelled, databaseswitch.EventAborting, databaseswitch.EventFailed:
		s.releaseMetrics.Decision(releasemetrics.GuardDatabaseSwitch, string(event))
	}
}

// reportDatabaseSwitchTick records the switch worker's liveness and retries.
func (s *server) reportDatabaseSwitchTick(ok bool, at time.Time) {
	if ok {
		s.releaseMetrics.Pass(releasemetrics.WorkerDatabaseSwitches, at)
		return
	}
	s.releaseMetrics.Error(releasemetrics.WorkerDatabaseSwitches)
}

func (s *server) appendDatabaseSwitchAudit(ctx context.Context, sw state.DatabaseSwitch, step string) {
	deploymentID := sw.FromDeploymentID
	if deploymentID == "" {
		deploymentID = sw.TargetDeploymentID
	}
	depUUID, err := uuid.Parse(deploymentID)
	if err != nil {
		return
	}
	var acctUUID *uuid.UUID
	if parsed, err := uuid.Parse(sw.AccountID); err == nil {
		acctUUID = &parsed
	}
	data := safetext.JSONObject(map[string]any{
		"from": sw.FromDeploymentID, "to": sw.TargetDeploymentID, "phase": "database_switch_" + step,
		"switch_id": sw.ID, "source_database_id": sw.SourceDatabaseID, "target_database_id": sw.TargetDatabaseID,
		"restore_point": sw.RestorePoint.Format(time.RFC3339), "failure_code": sw.FailureCode, "health_status": sw.HealthStatus,
		"crossed_releases": sw.UndoneDeploymentIDs,
	})
	if _, err := s.store.AppendDeploymentAudit(ctx, state.DeploymentAudit{
		DeploymentID: depUUID, AccountID: acctUUID, Kind: state.DeployRolledBack, Actor: "apid:database_switch",
		At: time.Now().UTC(), Data: json.RawMessage(data),
	}); err != nil {
		s.log.Warn("database switch: append deployment_audit failed", "switch", sw.ID, "err", err)
	}
}

// databaseSwitchCanVerify refuses a switch whose staged credential the
// platform could not verify, before it restores anything. Without it the
// switch retried its verification phase for 30 minutes and then failed
// (production 2026-11-17: runtime credentials were sealed to secretd's runtime
// domain, and neither secretd's verifier nor the domain identity was available
// to apid).
func (s *server) databaseSwitchCanVerify(w http.ResponseWriter, r *http.Request, app state.App) bool {
	if s.managedPostgresBindings.CanVerifyCutoverCredentials() {
		return true
	}
	s.log.WarnContext(r.Context(), "database switch refused: staged credentials cannot be verified; configure apid's secretd verifier (FAAS_APID_SECRETD_TARGET) or stop sealing runtime credentials to the domain",
		"app", app.ID)
	api.WriteProblem(w, api.ErrDatabaseSwitchUnavailable(
		"Database switches are temporarily unavailable: the platform cannot verify the restored copy's credentials.",
		"Restore the database with gregale postgres restore and attach the copy, or retry later."))
	return false
}
