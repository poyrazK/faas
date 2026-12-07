package managedpg

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

type rehearsalAppFixture struct {
	app     state.App
	binding state.GitHubBinding
}

func (f rehearsalAppFixture) AppByID(context.Context, string) (state.App, error) { return f.app, nil }
func (f rehearsalAppFixture) AccountByID(context.Context, string) (state.Account, error) {
	now := time.Now()
	return state.Account{ID: f.app.AccountID, Status: state.AccountActive, EmailVerifiedAt: &now}, nil
}
func (f rehearsalAppFixture) GetGithubInstallBindingForApp(context.Context, string, string) (state.GitHubBinding, error) {
	return f.binding, nil
}

type quotaRehearsalDatabases struct {
	testMigrationDatabases
	quotaFull bool
	major     int
}

func (d *quotaRehearsalDatabases) CreateMigrationRehearsalDatabase(ctx context.Context, account, source, id string, storage int64) (managedpostgres.Database, error) {
	if d.quotaFull {
		return managedpostgres.Database{}, managedpostgres.ErrQuotaExceeded
	}
	database, err := d.testMigrationDatabases.CreateMigrationRehearsalDatabase(ctx, account, source, id, storage)
	database.Spec.PostgresMajor = d.major
	return database, err
}

func openMigrationPullRequestTest(t *testing.T) (*pgxpool.Pool, testMigrationDatabases) {
	t.Helper()
	catalog, backend := openMigrationRehearsalTest(t)
	if _, err := catalog.Exec(t.Context(), "CREATE TABLE apps (id uuid PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	applyRehearsalTestMigration(t, catalog, "20261129232821200_managed_postgres_rehearsal_pull_requests.sql")
	applyRehearsalTestMigration(t, catalog, "20261129232821400_postgres_rehearsal_retry_generation.sql")
	applyRehearsalTestMigration(t, catalog, "20261207194723270_postgres_migration_lock_risks.sql")
	applyRehearsalTestMigration(t, catalog, "20261207194723280_postgres_migration_lock_probes.sql")
	applyRehearsalTestMigration(t, catalog, "20261207194723300_postgres_migration_traffic_setup.sql")
	return catalog, backend
}

func TestPostgresMigrationPullRequestBaseAdvance(t *testing.T) {
	catalog, backend := openMigrationPullRequestTest(t)
	ctx := t.Context()
	app := state.App{ID: uuid.NewString(), AccountID: uuid.NewString(), Slug: "orders", RootDir: "apps/orders"}
	binding := state.GitHubBinding{AppID: app.ID, AccountID: app.AccountID, BindingID: uuid.NewString(), InstallID: 17,
		RepoID: 39, RepoFullName: "acme/orders", ProductionBranch: "main"}
	if _, err := catalog.Exec(ctx, "INSERT INTO apps(id) VALUES($1)", app.ID); err != nil {
		t.Fatal(err)
	}
	firstBase, secondBase, head := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	live := ci.PullRequestState{Number: 42, State: "open", BaseBranch: "main", BaseSHA: firstBase, HeadSHA: head,
		BaseRepositoryID: binding.RepoID, HeadRepositoryID: binding.RepoID, BaseRepository: binding.RepoFullName, HeadRepository: binding.RepoFullName}
	rollout, err := ParseRollout("pilot", app.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	store := NewMigrationRehearsalStore(catalog)
	sourceDB := uuid.NewString()
	baseSQL := "CREATE TABLE orders(id int primary key, fulfillment_note text);"
	started := 0
	migrationBindingReady := true
	var publishErr error
	apps := &rehearsalAppFixture{app, binding}
	databases := &quotaRehearsalDatabases{testMigrationDatabases: backend, major: 16}
	var published []api.PostgresMigrationPullRequest
	p := MigrationPullRequests{
		Runs: store, Apps: apps, Rollout: rollout,
		Resolve: func(context.Context, state.GitHubBinding, int64) (ci.PullRequestState, error) { return live, nil },
		Source: func(_ context.Context, _ state.GitHubBinding, sha, root string, base bool) (postgresrehearsal.PRSource, error) {
			source := postgresrehearsal.PRSource{Migrations: map[string]string{"001.sql": baseSQL}}
			if base {
				source.Config = &postgresrehearsal.PRConfig{SourceDatabaseID: sourceDB}
				source.LockProbe = sha == firstBase
				if sha == firstBase {
					source.Traffic = &postgresrehearsal.TrafficWorkload{
						ReadSQL:  "SELECT fulfillment_note FROM orders WHERE id = 1",
						WriteSQL: "UPDATE orders SET fulfillment_note = 'synthetic' WHERE id = 1",
					}
				}
				source.Fixture = "INSERT INTO orders VALUES (1, 'synthetic');"
				source.Smoke = "SELECT fulfillment_note = 'synthetic' FROM orders WHERE id = 1"
				if sha == secondBase {
					source.Smoke = "SELECT archived_note = 'synthetic' FROM orders WHERE id = 1"
				}
			} else {
				source.Migrations["002.sql"] = "ALTER TABLE orders ADD COLUMN shipping_note text; UPDATE orders SET shipping_note = fulfillment_note;"
				source.Migrations["003.sql"] = "-- Index the shipping note\nCREATE INDEX shipping_note_lookup ON orders (shipping_note);"
				source.Smoke = "SELECT shipping_note = 'synthetic' AND to_regclass('public.shipping_note_lookup') IS NOT NULL FROM orders WHERE id = 1"
				if root == "apps/checkout" {
					source.Smoke = "SELECT shipping_note = 'expected by checkout' FROM orders WHERE id = 1"
				}
			}
			return source, nil
		},
		SourceMajor: func(_ context.Context, account, appID, database string) (int, error) {
			if account != app.AccountID || appID != app.ID || database != sourceDB {
				t.Fatalf("source checked for the wrong account, app, or database: %s %s %s", account, appID, database)
			}
			if !migrationBindingReady {
				return 0, api.NewProblem(409, "rehearsal_migration_binding_required", "Migration binding required", "")
			}
			return databases.major, nil
		},
		Start: func(ctx context.Context, app state.App, plan api.PostgresMigrationRehearsalRequest, options HostedMigrationOptions) (api.PostgresMigrationRehearsal, error) {
			return store.StartHosted(ctx, app.AccountID, app.ID, plan, options, func() error {
				if !migrationBindingReady {
					return api.NewProblem(409, "rehearsal_migration_binding_required", "Migration binding required", "")
				}
				started++
				return nil
			})
		},
		Publish: func(_ context.Context, _ state.GitHubBinding, _ state.App, _ ci.PullRequestState, view api.PostgresMigrationPullRequest) error {
			published = append(published, view)
			return publishErr
		},
	}
	worker := MigrationRehearsalWorker{Store: store, Databases: databases, Logger: slog.Default(),
		Ownership: func(ctx context.Context, _ string) (context.Context, error) { return ctx, nil }}
	poll := func() {
		t.Helper()
		// Wake the row as a repeated webhook would, without wall-clock sleeps.
		for range 2 {
			if err := p.Track(ctx, binding, live.Number); err != nil {
				t.Fatal(err)
			}
		}
		if worked, err := p.next(ctx); !worked || !errors.Is(err, publishErr) {
			t.Fatalf("PR reconciliation: worked=%t err=%v", worked, err)
		}
	}
	read := func() api.PostgresMigrationPullRequest {
		t.Helper()
		pr, err := p.Get(ctx, apps.app, binding, live.Number)
		if err != nil {
			t.Fatal(err)
		}
		return pr
	}
	execute := func() {
		t.Helper()
		if err := worker.executeNext(ctx); err != nil {
			t.Fatal(err)
		}
		if err := worker.cleanup(ctx); err != nil {
			t.Fatal(err)
		}
	}
	live.Draft = true
	if _, err := p.Get(ctx, apps.app, binding, live.Number); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("untracked draft got a verdict: %v", err)
	}
	live.Draft = false
	untracked := read()
	if untracked.Status != "checking" || untracked.Code != "rehearsal_tracking_pending" ||
		untracked.BaseSHA != firstBase || untracked.HeadSHA != head || untracked.Run != nil {
		t.Fatalf("verified PR should be pending until its first webhook: %+v", untracked)
	}
	if verdict := postgresrehearsal.AssessPullRequest(untracked, firstBase, head).Readiness; verdict.Status != "pending" {
		t.Fatalf("the gate did not wait for PR tracking: %+v", verdict)
	}
	poll()
	poll()
	queued := read()
	if queued.Status != "queued" || queued.LockProbe != nil || queued.Traffic != nil || queued.LockRisks == nil || len(*queued.LockRisks) != 1 {
		t.Fatalf("queued rehearsal lacked lock advisory: %+v", queued)
	}
	if setup := queued.TrafficSetup; setup == nil || setup.Status != api.PostgresMigrationTrafficSetupEnabled ||
		setup.Measurement == nil || setup.Measurement.Status != api.PostgresMigrationTrafficWaitingForRehearsal ||
		setup.Measurement.Code != "traffic_measurement_waiting" {
		t.Fatalf("queued rehearsal should explain missing traffic evidence: %+v", setup)
	}
	if risk := (*queued.LockRisks)[0]; risk.Code != api.PostgresMigrationIndexBuildBlocksWrites ||
		risk.Path != "apps/orders/migrations/003.sql" || risk.Line != 2 || risk.Table != "orders" {
		t.Fatalf("unexpected queued advisory: %+v", risk)
	}
	if last := published[len(published)-1]; last.BaseSHA != firstBase || last.LockRisks == nil ||
		len(*last.LockRisks) != 1 || (*last.LockRisks)[0] != (*queued.LockRisks)[0] {
		t.Fatalf("GitHub projection lacked the queued advisory: %+v", last)
	}
	execute()
	poll()
	first := read()
	if first.Status != "passed" || first.Run == nil || first.Run.CleanedAt == nil || started != 1 {
		t.Fatalf("initial result: %+v, starts=%d", first, started)
	}
	if first.AppRoot != app.RootDir || first.Run.TestedPostgresMajor != 16 {
		t.Fatalf("completed run lacked the verified replay directory or version: %+v", first)
	}
	if probe := first.LockProbe; probe == nil || probe.Outcome != api.PostgresMigrationContentionObserved ||
		probe.Schema != "public" || probe.Table != "orders" || probe.Path != "apps/orders/migrations/003.sql" ||
		probe.Line != 2 || probe.LockBudgetMS != api.PostgresMigrationLockBudgetMS {
		t.Fatalf("expected PostgreSQL to confirm the synthetic writer blocked the index: %+v", probe)
	}
	if probe := published[len(published)-1].LockProbe; probe == nil || *probe != *first.LockProbe {
		t.Fatalf("check did not receive the verified probe result: %+v", probe)
	}
	if traffic, checkTraffic := first.Traffic, published[len(published)-1].Traffic; traffic == nil ||
		traffic.Path != "apps/orders/migrations/003.sql" || traffic.Baseline == nil || checkTraffic == nil ||
		checkTraffic.Outcome != traffic.Outcome || checkTraffic.Path != traffic.Path {
		t.Fatalf("verified pair did not expose retained traffic evidence: API %+v, check %+v", traffic, checkTraffic)
	}
	if setup := first.TrafficSetup; setup == nil || setup.Measurement == nil || setup.Measurement.Status != first.Traffic.Outcome {
		t.Fatalf("completed rehearsal should explain its measured outcome: %+v", setup)
	}
	if verdict := postgresrehearsal.AssessPullRequest(first, firstBase, head).Readiness; !verdict.Passed || verdict.Status != "passed" {
		t.Fatalf("real SQL evidence did not clear the gate: %+v", verdict)
	}
	if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_migration_rehearsals SET expires_at=now()-interval '1 minute' WHERE run_id=$1", first.Run.RunID); err != nil {
		t.Fatal(err)
	}
	if verdict := postgresrehearsal.AssessPullRequest(read(), firstBase, head).Readiness; !verdict.Passed {
		t.Fatalf("the database lifetime invalidated retained evidence: %+v", verdict)
	}

	migrationBindingReady = false
	if verdict := postgresrehearsal.AssessPullRequest(read(), firstBase, head).Readiness; verdict.Passed ||
		verdict.Status != "pending" || verdict.Code != "rehearsal_migration_binding_required" {
		t.Fatalf("removed binding left the gate green: %+v", verdict)
	}
	poll()
	if last := published[len(published)-1]; last.Status != "waiting" || last.Code != "rehearsal_migration_binding_required" || last.HeadSHA != head {
		t.Fatalf("removed binding left the GitHub check green: %+v", last)
	}
	migrationBindingReady = true
	poll()
	if restored := read(); restored.Status != "passed" || restored.Run == nil || restored.Run.RunID != first.Run.RunID || started != 1 {
		t.Fatalf("restored binding did not reuse evidence for the same source: %+v, starts=%d", restored, started)
	}

	live.BaseSHA = secondBase
	stale := read()
	if stale.Status != "checking" || stale.Run != nil || stale.AppRoot != "" || stale.LockRisks != nil || stale.LockProbe != nil || stale.Traffic != nil ||
		stale.HeadSHA != head || stale.BaseSHA != secondBase {
		t.Fatalf("previous result remained current: %+v", stale)
	}
	if setup := stale.TrafficSetup; setup == nil || setup.Status != api.PostgresMigrationTrafficSetupChecking || setup.Measurement != nil {
		t.Fatalf("previous traffic setup remained current after a base advance: %+v", setup)
	}
	if budget := stale.TrafficBudget; budget == nil || budget.Code != api.PostgresMigrationTrafficBudgetPending || budget.Path != "" {
		t.Fatalf("previous traffic decision remained current after a base advance: %+v", budget)
	}
	if verdict := postgresrehearsal.AssessPullRequest(stale, secondBase, head).Readiness; verdict.Passed || verdict.Status != "pending" {
		t.Fatalf("the gate stopped waiting for the live pair: %+v", verdict)
	}
	if verdict := postgresrehearsal.AssessPullRequest(stale, firstBase, head).Readiness; verdict.Passed ||
		verdict.Status != "stale" || verdict.Code != "commit_pair_changed" {
		t.Fatalf("gate accepted old evidence after a base-only advance: %+v", verdict)
	}
	publishErr = errors.New("GitHub Checks unavailable")
	poll()
	if last := published[len(published)-1]; last.Status != "checking" || last.BaseSHA != secondBase || last.HeadSHA != head ||
		last.Run != nil || last.LockRisks != nil || last.LockProbe != nil || last.Traffic != nil || started != 1 {
		t.Fatalf("previous green check was not invalidated first: %+v, starts=%d", last, started)
	}
	poll()
	if current := read(); current.Run == nil || current.Status != "queued" || started != 2 {
		t.Fatalf("advisory write failure blocked the new rehearsal: %+v", current)
	}
	publishErr = nil
	execute()
	poll()
	second := read()
	if second.Status != "failed" || second.LockProbe != nil || second.Run == nil || second.Run.Step != "base_smoke" ||
		second.Run.BaseSmoke == nil || second.Run.BaseSmoke.SQLState != "42703" ||
		second.Run.CleanedAt == nil || second.Run.RunID == first.Run.RunID ||
		second.Run.DatabaseID == first.Run.DatabaseID || started != 2 {
		t.Fatalf("replacement result: %+v, starts=%d", second, started)
	}
	if verdict := postgresrehearsal.AssessPullRequest(second, secondBase, head).Readiness; verdict.Passed ||
		verdict.Status != "failed" || verdict.Code != "runtime_incompatible" {
		t.Fatalf("gate lost the new pair's SQL failure: %+v", verdict)
	}

	live.BaseSHA = firstBase
	poll()
	poll()
	returned := read()
	if returned.Status != "passed" || returned.Run == nil || returned.Run.RunID != first.Run.RunID ||
		returned.LockRisks == nil || len(*returned.LockRisks) != 1 || returned.LockProbe == nil ||
		*returned.LockProbe != *first.LockProbe || started != 2 {
		t.Fatalf("returning to an earlier pair duplicated its run: %+v, starts=%d", returned, started)
	}
	if run, err := store.Get(ctx, app.AccountID, app.ID, second.Run.RunID); err != nil || run.Status != "failed" {
		t.Fatalf("historical run: %+v %v", run, err)
	}

	apps.app.RootDir = "apps/checkout"
	migrationBindingReady = false
	pending := read()
	if pending.Status != "checking" || pending.Code != "rehearsal_source_changed" || pending.Run != nil || pending.LockRisks != nil {
		t.Fatalf("old source directory's evidence was reused: %+v", pending)
	}
	if setup := pending.TrafficSetup; setup == nil || setup.Status != api.PostgresMigrationTrafficSetupChecking || setup.Path != "" {
		t.Fatalf("old app directory's traffic setup was reused: %+v", setup)
	}
	poll()
	if last := published[len(published)-1]; last.Status != "checking" || last.Code != "rehearsal_source_changed" || last.Run != nil {
		t.Fatalf("previous check was not invalidated after the source change: %+v", last)
	}
	poll()
	waiting := read()
	if waiting.Status != "waiting" || waiting.Code != "rehearsal_migration_binding_required" || waiting.Run != nil || started != 2 {
		t.Fatalf("missing migration binding should wait without a run: %+v, starts=%d", waiting, started)
	}
	migrationBindingReady = true
	poll()
	execute()
	poll()
	changed := read()
	if changed.Status != "failed" || changed.Run == nil || changed.Run.RunID == first.Run.RunID ||
		changed.Run.HeadSmoke == nil || changed.Run.HeadSmoke.Code != "assertion_failed" || started != 3 {
		t.Fatalf("binding recovery did not rehearse the new source on the same commits: %+v, starts=%d", changed, started)
	}

	apps.app.RootDir = app.RootDir
	poll()
	poll()
	if current := read(); current.Status != "passed" || current.Run == nil || current.Run.RunID != first.Run.RunID {
		t.Fatalf("returning to the same source inputs should reuse the original receipt: %+v", current)
	}

	if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_migration_rehearsals SET cleaned_at=now()-interval '15 days' WHERE run_id=$1", first.Run.RunID); err != nil {
		t.Fatal(err)
	}
	if err := store.prune(ctx); err != nil {
		t.Fatal(err)
	}
	if verdict := postgresrehearsal.AssessPullRequest(read(), firstBase, head).Readiness; verdict.Passed ||
		verdict.Status != "expired" || verdict.Code != "rehearsal_evidence_expired" {
		t.Fatalf("gate accepted pruned evidence: %+v", verdict)
	}

	live.HeadSHA = strings.Repeat("d", 40)
	databases.quotaFull = true
	poll()
	poll()
	execute()
	poll()
	blocked := read()
	if blocked.Status != "waiting" || blocked.Code != "database_quota_exceeded" ||
		blocked.Run == nil || blocked.Run.Status != "failed" || blocked.Run.CleanedAt == nil {
		t.Fatalf("temporary quota failure should wait for a retry: %+v", blocked)
	}
	poll()
	if current := read(); current.Run == nil || current.Run.RunID != blocked.Run.RunID {
		t.Fatalf("retry ignored its backoff: %+v", current)
	}
	if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_migration_rehearsals SET cleaned_at=now()-interval '2 minutes' WHERE run_id=$1", blocked.Run.RunID); err != nil {
		t.Fatal(err)
	}
	databases.quotaFull = false
	poll()
	poll()
	execute()
	poll()
	retried := read()
	if retried.Status != "passed" || retried.BaseSHA != firstBase || retried.HeadSHA != live.HeadSHA ||
		retried.Run == nil || retried.Run.RunID == blocked.Run.RunID || retried.Run.DatabaseID == blocked.Run.DatabaseID {
		t.Fatalf("recovered quota did not produce fresh evidence on the same commits: %+v", retried)
	}
	if original, err := store.Get(ctx, app.AccountID, app.ID, blocked.Run.RunID); err != nil || original.Status != "failed" {
		t.Fatalf("the retry lost the previous run: %+v, %v", original, err)
	}

	databases.major = 17
	if readiness := postgresrehearsal.AssessPullRequest(read(), firstBase, live.HeadSHA).Readiness; readiness.Passed ||
		readiness.Status != "pending" || readiness.Code != rehearsalPostgresVersionChanged {
		t.Fatalf("a major upgrade reused the previous passing evidence: %+v", readiness)
	}
	poll()
	if last := published[len(published)-1]; last.Status != "checking" || last.Code != rehearsalPostgresVersionChanged {
		t.Fatalf("the advisory check did not invalidate the old version: %+v", last)
	}
	poll()
	execute()
	poll()
	upgraded := read()
	if upgraded.Status != "passed" || upgraded.BaseSHA != retried.BaseSHA || upgraded.HeadSHA != retried.HeadSHA ||
		upgraded.Run == nil || upgraded.Run.RunID == retried.Run.RunID || upgraded.Run.DatabaseID == retried.Run.DatabaseID {
		t.Fatalf("the source upgrade did not start fresh evidence for the same commits: %+v", upgraded)
	}
	if run, err := store.get(ctx, app.AccountID, app.ID, upgraded.Run.RunID); err != nil || run.TestedPostgresMajor != 17 {
		t.Fatalf("the upgraded rehearsal did not record its major version: %+v, %v", run, err)
	}

	apps.app.RootDir = "apps/checkout"
	poll()
	poll()
	execute()
	poll()
	failed := read()
	if failed.Status != "failed" || failed.Code != "runtime_incompatible" || failed.Run == nil {
		t.Fatalf("expected final smoke failure: %+v", failed)
	}
	databases.major = 18
	if readiness := postgresrehearsal.AssessPullRequest(read(), firstBase, live.HeadSHA).Readiness; readiness.Status != "pending" ||
		readiness.Code != rehearsalPostgresVersionChanged {
		t.Fatalf("the previous version's failure still blocks the current source: %+v", readiness)
	}
	poll()
	poll()
	execute()
	poll()
	retested := read()
	if retested.Status != "failed" || retested.Code != "runtime_incompatible" || retested.Run == nil ||
		retested.Run.RunID == failed.Run.RunID || retested.BaseSHA != failed.BaseSHA || retested.HeadSHA != failed.HeadSHA {
		t.Fatalf("the same commits did not get a new verdict on the upgraded version: %+v", retested)
	}
	if run, err := store.get(ctx, app.AccountID, app.ID, retested.Run.RunID); err != nil || run.TestedPostgresMajor != 18 {
		t.Fatalf("the replacement verdict did not record the new version: %+v, %v", run, err)
	}
}

func TestPostgresMigrationPullRequestTrafficSetupOnly(t *testing.T) {
	catalog, _ := openMigrationPullRequestTest(t)
	ctx := t.Context()
	app := state.App{ID: uuid.NewString(), AccountID: uuid.NewString(), Slug: "orders", RootDir: "apps/orders"}
	binding := state.GitHubBinding{AppID: app.ID, AccountID: app.AccountID, BindingID: uuid.NewString(),
		InstallID: 17, RepoID: 39, RepoFullName: "acme/orders", ProductionBranch: "main"}
	if _, err := catalog.Exec(ctx, "INSERT INTO apps(id) VALUES($1)", app.ID); err != nil {
		t.Fatal(err)
	}
	rollout, err := ParseRollout("pilot", app.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	base, head, activatedBase := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	live := ci.PullRequestState{Number: 7, State: "open", BaseBranch: "main", BaseSHA: base, HeadSHA: head,
		BaseRepositoryID: binding.RepoID, HeadRepositoryID: binding.RepoID, BaseRepository: binding.RepoFullName, HeadRepository: binding.RepoFullName}
	db := uuid.NewString()
	var published api.PostgresMigrationPullRequest
	sourceReads := 0
	p := MigrationPullRequests{
		Runs: NewMigrationRehearsalStore(catalog), Apps: rehearsalAppFixture{app, binding}, Rollout: rollout,
		Resolve: func(context.Context, state.GitHubBinding, int64) (ci.PullRequestState, error) { return live, nil },
		Source: func(_ context.Context, _ state.GitHubBinding, sha, _ string, isBase bool) (postgresrehearsal.PRSource, error) {
			sourceReads++
			source := postgresrehearsal.PRSource{Migrations: map[string]string{"001.sql": "CREATE TABLE orders(id int);"}}
			if isBase {
				source.Config = &postgresrehearsal.PRConfig{SourceDatabaseID: db}
				if sha == activatedBase {
					source.Traffic = &postgresrehearsal.TrafficWorkload{ReadSQL: "SELECT id FROM orders", WriteSQL: "UPDATE orders SET id=1"}
				}
			} else {
				source.CandidateTraffic.Present = true
			}
			return source, nil
		},
		Start: func(context.Context, state.App, api.PostgresMigrationRehearsalRequest, HostedMigrationOptions) (api.PostgresMigrationRehearsal, error) {
			t.Fatal("setup-only PR should not reserve a rehearsal")
			return api.PostgresMigrationRehearsal{}, nil
		},
		Publish: func(_ context.Context, _ state.GitHubBinding, _ state.App, _ ci.PullRequestState, view api.PostgresMigrationPullRequest) error {
			published = view
			return nil
		},
	}
	poll := func() {
		t.Helper()
		if err := p.Track(ctx, binding, live.Number); err != nil {
			t.Fatal(err)
		}
		if worked, err := p.next(ctx); err != nil || !worked {
			t.Fatalf("reconciliation: worked=%t, err=%v", worked, err)
		}
	}
	read := func() api.PostgresMigrationPullRequest {
		t.Helper()
		before := sourceReads
		out, err := p.Get(ctx, app, binding, live.Number)
		if err != nil || sourceReads != before {
			t.Fatalf("status should read retained evidence: %+v, %v", out, err)
		}
		return out
	}
	poll()
	poll()
	pending := read()
	if setup := pending.TrafficSetup; pending.Status != "skipped" || pending.Code != "no_new_migrations" ||
		setup == nil || setup.Status != api.PostgresMigrationTrafficSetupPendingBaseMerge || setup.Code != "traffic_workload_pending_base_merge" ||
		setup.Revision != "head" || setup.Path != "apps/orders/.gregale/postgres-migration-traffic.json" ||
		published.TrafficSetup == nil || published.TrafficSetup.Status != setup.Status {
		t.Fatalf("setup-only PR did not surface merge guidance: %+v, check %+v", pending, published)
	}

	live.BaseSHA = activatedBase
	if setup := read().TrafficSetup; setup == nil || setup.Status != api.PostgresMigrationTrafficSetupChecking || setup.Measurement != nil {
		t.Fatalf("old setup was exposed after a same-head base advance: %+v", setup)
	}
	poll()
	if setup := published.TrafficSetup; setup == nil || setup.Status != api.PostgresMigrationTrafficSetupChecking {
		t.Fatalf("check did not switch to diagnostics for the new pair: %+v", published)
	}
	poll()
	active := read()
	if setup := active.TrafficSetup; active.Status != "skipped" || active.Code != "no_new_migrations" || setup == nil ||
		setup.Status != api.PostgresMigrationTrafficSetupEnabled || setup.Revision != "base" || setup.Measurement == nil ||
		setup.Measurement.Status != api.PostgresMigrationTrafficNotMeasured || setup.Measurement.Code != "no_new_migrations" ||
		published.TrafficSetup == nil || published.TrafficSetup.Measurement == nil ||
		published.TrafficSetup.Measurement.NextAction != setup.Measurement.NextAction {
		t.Fatalf("enabled setup should explain why there is no measurement: %+v, check %+v", active, published)
	}
}

func TestPostgresMigrationPullRequestDistinguishesCapacity(t *testing.T) {
	run := api.PostgresMigrationRehearsal{Status: "failed", Code: "database_quota_exceeded"}
	status, code := managedRunConclusion(run)
	if status != "blocked" || code != run.Code || !exposesMigrationRun(status, code) {
		t.Fatalf("got %s %s", status, code)
	}
}
