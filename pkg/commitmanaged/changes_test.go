// adr: 20261112140000
package commitmanaged

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	commitwork "github.com/onebox-faas/faas/pkg/commit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

type changesEnv struct {
	store    *state.PgStore
	control  *pgxpool.Pool
	customer *pgxpool.Pool
	account  state.Account
	app      state.App
	source   state.CommitSource
	manager  *Manager
}

func newChangesEnv(t *testing.T, withBinding bool) *changesEnv {
	t.Helper()
	ctx := t.Context()
	control := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, control); err != nil {
		t.Fatal(err)
	}
	customer := pgtest.OpenDatabase(t)
	store := state.NewPgStore(control)
	acct, err := store.CreateAccount(ctx, "changes-"+uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "orders-worker-" + uuid.NewString()[:8], RAMMB: 512, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if withBinding {
		if _, err := store.CreateQueueBinding(ctx, state.QueueBinding{AccountID: acct.ID, AppID: app.ID, Name: "order-changes",
			QueueName: "order-changes", Mode: "pull", WorkloadClass: state.WorkloadClassWorker, Enabled: true, MaxConcurrency: 1}); err != nil {
			t.Fatal(err)
		}
	}
	feeds := []commitwork.ChangeFeed{{Name: "orders", Table: "public.orders", Columns: []string{"id", "status"}}}
	raw, _ := json.Marshal(feeds)
	src, err := store.UpsertCommitChangesSource(ctx, acct.ID, app.ID, "changes-"+app.Slug,
		state.CommitChangesConfig{QueueName: "order-changes", Feeds: raw, PollIntervalMS: 60000})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := commitwork.SealConnection(identity.Recipient(), src.ID, "postgres://relay:pw@db.example.com/shop?sslmode=verify-full")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetCommitSourceConnection(ctx, acct.ID, src.ID, sealed); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE public.orders (id int PRIMARY KEY, status text NOT NULL, secret text)`,
	} {
		if _, err := customer.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	pw, _ := commitwork.NewRelayPassword()
	tx, err := customer.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, err := commitwork.InstallChanges(ctx, tx, commitwork.ChangesInstall{SourceID: src.ID, Feeds: feeds, RelayPassword: pw})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = customer.Exec(context.Background(), `DROP OWNED BY `+res.RelayRole)
		_, _ = customer.Exec(context.Background(), `DROP ROLE IF EXISTS `+res.RelayRole)
	})
	env := &changesEnv{store: store, control: control, customer: customer, account: acct, app: app, source: src}
	env.manager = &Manager{Store: store, Identities: []*agekey.Identity{identity},
		Open: func(ctx context.Context, _ string, _ commitwork.NetworkPolicy) (*pgxpool.Pool, error) {
			return pgxpool.NewWithConfig(ctx, customer.Config().Copy())
		}}
	return env
}

func (e *changesEnv) pending(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.customer.QueryRow(t.Context(), `SELECT count(*) FROM public.gregale_outbox WHERE accepted_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *changesEnv) makeDue(t *testing.T) {
	t.Helper()
	if _, err := e.control.Exec(t.Context(), `UPDATE commit_sources SET relay_next_poll_at='-infinity',
 last_checked_at=clock_timestamp()-interval '2 minutes' WHERE id=$1::uuid`, e.source.ID); err != nil {
		t.Fatal(err)
	}
}

func TestChangesReceiptCheckpointSurvivesPlanDowngrade(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, true)
	ctx := t.Context()
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.orders(id,status) VALUES(1,repeat('x',100000))`); err != nil {
		t.Fatal(err)
	}
	var eventID string
	if err := e.customer.QueryRow(ctx, `SELECT event_id::text FROM public.gregale_outbox`).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	prior, err := e.store.CommitReceiptByEvent(ctx, e.account.ID, e.source.ID, eventID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.customer.Exec(ctx, `UPDATE public.gregale_outbox SET accepted_at=NULL,receipt_id=NULL,invocation_id=NULL,
 next_attempt_at='-infinity' WHERE event_id=$1::uuid`, eventID); err != nil {
		t.Fatal(err)
	}
	if err := e.store.UpdateAccountPlan(ctx, e.account.ID, api.PlanHobby); err != nil {
		t.Fatal(err)
	}
	// An independent follow-up capture on the same ordering key must move too.
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.gregale_outbox(event_id,event_type,payload,group_key)
 SELECT gen_random_uuid(),event_type,jsonb_set(payload,'{after,status}','"small"'),group_key
 FROM public.gregale_outbox WHERE event_id=$1::uuid`, eventID); err != nil {
		t.Fatal(err)
	}
	e.makeDue(t)
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var receipt string
	if err := e.customer.QueryRow(ctx, `SELECT coalesce(receipt_id::text,'') FROM public.gregale_outbox
 WHERE event_id=$1::uuid`, eventID).Scan(&receipt); err != nil || receipt != prior.ID {
		t.Fatalf("lost checkpoint recovered receipt %s, want %s: %v", receipt, prior.ID, err)
	}
	if got := e.pending(t); got != 0 {
		t.Fatalf("%d rows still pending after receipt recovery", got)
	}
}

func TestChangesConfigurationActivatesOnlyAfterInstallation(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, true)
	ctx := t.Context()
	database := uuid.NewString()
	_, previous, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	previous.ManagedDatabaseID = database
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, previous,
		func(context.Context, string, bool, string) ([]byte, error) {
			t.Fatal("replacing an existing external database reached the installer")
			return nil, nil
		}); !errors.Is(err, state.ErrCommitChangesDatabaseReplacement) {
		t.Fatalf("replacing an external database: %v", err)
	}
	if _, err := e.control.Exec(ctx, `UPDATE commit_sources SET managed_database_id=$2::uuid WHERE id=$1::uuid`, e.source.ID, database); err != nil {
		t.Fatal(err)
	}
	e.makeDue(t)
	leased, err := e.store.ClaimCommitRelaySources(ctx, 1, state.CommitRelaySourceLease)
	if err != nil || len(leased) != 1 {
		t.Fatalf("claim source: %v %v", leased, err)
	}
	cfg := leased[0].Changes
	cfg.QueueName = "new-queue"
	switchDatabase := cfg
	switchDatabase.ManagedDatabaseID = uuid.NewString()
	shouldNotInstall := func(context.Context, string, bool, string) ([]byte, error) {
		t.Fatal("replacement database reached installer")
		return nil, nil
	}
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, switchDatabase,
		shouldNotInstall); !errors.Is(err, state.ErrCommitChangesDatabaseReplacement) {
		t.Fatalf("replacing a bound managed database: %v", err)
	}
	if err := e.store.SetCommitSourceConnection(ctx, e.account.ID, e.source.ID, []byte("replacement")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("manual credential changed a managed source: %v", err)
	}
	driverErr := errors.New("fixture installation failed")
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg,
		func(_ context.Context, source string, preserveLogin bool, _ string) ([]byte, error) {
			if source != e.source.ID || !preserveLogin {
				t.Fatalf("install received source %s, preserveLogin=%t", source, preserveLogin)
			}
			return nil, driverErr
		}); !errors.Is(err, driverErr) {
		t.Fatalf("configure with failed installation: %v", err)
	}
	_, unchanged, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || unchanged.QueueName != leased[0].Changes.QueueName || unchanged.ManagedDatabaseID != database || !unchanged.Connected {
		t.Fatalf("failed installation changed active config: %+v (%v)", unchanged, err)
	}
	if current, err := e.store.CommitRelaySourceCurrent(ctx, leased[0]); err != nil || !current {
		t.Fatalf("failed installation invalidated the old poll: %t %v", current, err)
	}
	replacement := []byte("sealed fixture credential")
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg,
		func(_ context.Context, _ string, _ bool, _ string) ([]byte, error) { return replacement, nil }); err != nil {
		t.Fatal(err)
	}
	_, active, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || active.QueueName != cfg.QueueName || active.ManagedDatabaseID != cfg.ManagedDatabaseID || !active.Connected {
		t.Fatalf("successful install did not activate new config: %+v (%v)", active, err)
	}
	if current, err := e.store.CommitRelaySourceCurrent(ctx, leased[0]); err != nil || current {
		t.Fatalf("old poll survived successful activation: %t %v", current, err)
	}
	cfg.QueueName = "same-database-new-queue"
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg,
		func(_ context.Context, _ string, preserveLogin bool, _ string) ([]byte, error) {
			if !preserveLogin {
				t.Fatal("same database reconfiguration unexpectedly rotated a working login")
			}
			return nil, nil
		}); err != nil {
		t.Fatal(err)
	}
	next, err := e.store.ClaimCommitRelaySources(ctx, 1, state.CommitRelaySourceLease)
	if err != nil || len(next) != 1 || string(next[0].SealedConnection) != string(replacement) || next[0].Changes.QueueName != cfg.QueueName {
		t.Fatalf("same-database activation did not preserve the sealed connection: %d polls (%v)", len(next), err)
	}
	freshApp, err := e.store.CreateApp(ctx, state.App{AccountID: e.account.ID, Slug: "orders-worker-" + uuid.NewString()[:8], RAMMB: 512, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	var firstID string
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, freshApp.ID, freshApp.Slug, cfg,
		func(_ context.Context, source string, _ bool, _ string) ([]byte, error) {
			firstID = source
			return nil, driverErr
		}); !errors.Is(err, driverErr) {
		t.Fatalf("configure first install: %v", err)
	}
	reserved, configured, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, freshApp.ID)
	if err != nil || reserved.ID != firstID || reserved.Enabled || configured.Connected {
		t.Fatalf("failed first activation did not keep an inactive source ID: %+v (%v)", reserved, err)
	}
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, freshApp.ID, freshApp.Slug, switchDatabase,
		shouldNotInstall); !errors.Is(err, state.ErrCommitChangesDatabaseReplacement) {
		t.Fatalf("replacing a reservation before successful activation: %v", err)
	}
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, freshApp.ID, freshApp.Slug, cfg,
		func(_ context.Context, source string, preserveLogin bool, _ string) ([]byte, error) {
			if source != firstID || preserveLogin {
				t.Fatalf("retry got source %s, want %s with a replacement login", source, firstID)
			}
			return replacement, nil
		}); err != nil {
		t.Fatal(err)
	}
}

func TestChangesUninstallFencesConcurrentInstall(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	database := uuid.NewString()
	if _, err := e.control.Exec(ctx, `UPDATE commit_sources SET managed_database_id=$2::uuid WHERE id=$1::uuid`, e.source.ID, database); err != nil {
		t.Fatal(err)
	}
	_, cfg, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	providerErr := errors.New("database unavailable during uninstall")
	if err := e.store.UninstallCommitChangesSource(ctx, e.account.ID, e.app.ID,
		func(context.Context, string, string) error { return providerErr }); !errors.Is(err, providerErr) {
		t.Fatalf("uninstall failure: %v", err)
	}
	if source, err := e.store.CommitSourceByID(ctx, e.account.ID, e.source.ID); err != nil || source.Enabled {
		t.Fatalf("provider failure lost the pause: %+v, %v", source, err)
	}

	if _, err := e.store.SetCommitSourceEnabled(ctx, e.account.ID, e.source.ID, true); !errors.Is(err, state.ErrCommitChangesInstallRequired) {
		t.Fatalf("generic resume accepted uninstalled capture: %v", err)
	}

	cleanupStarted := make(chan struct{})
	releaseCleanup := make(chan struct{})
	uninstalled := make(chan error, 1)
	go func() {
		uninstalled <- e.store.UninstallCommitChangesSource(ctx, e.account.ID, e.app.ID,
			func(ctx context.Context, source, db string) error {
				if source != e.source.ID || db != database {
					return errors.New("unexpected uninstall target")
				}
				close(cleanupStarted)
				select {
				case <-releaseCleanup:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
	}()
	select {
	case <-cleanupStarted:
	case err := <-uninstalled:
		t.Fatalf("uninstall returned before cleanup: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	waitCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	installerCalled := false
	err = e.store.ConfigureCommitChangesSource(waitCtx, e.account.ID, e.app.ID, e.source.Name, cfg,
		func(context.Context, string, bool, string) ([]byte, error) {
			installerCalled = true
			return []byte("new sealed connection"), nil
		})
	stop()
	close(releaseCleanup)
	if err == nil || installerCalled {
		t.Fatalf("install bypassed in-progress removal: callback=%t err=%v", installerCalled, err)
	}
	if err := <-uninstalled; err != nil {
		t.Fatal(err)
	}
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg,
		func(context.Context, string, bool, string) ([]byte, error) {
			return []byte("new sealed connection"), nil
		}); err != nil {
		t.Fatal(err)
	}
	if source, err := e.store.CommitSourceByID(ctx, e.account.ID, e.source.ID); err != nil || !source.Enabled {
		t.Fatalf("reinstall did not activate the source: %+v, %v", source, err)
	}
}

func TestManagedChangesRestoreReplacesUnboundReservation(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, false)
	ctx := t.Context()
	database := uuid.NewString()
	if _, err := e.control.Exec(ctx, `UPDATE commit_sources SET managed_database_id=$2::uuid WHERE id=$1::uuid`, e.source.ID, database); err != nil {
		t.Fatal(err)
	}
	_, cfg, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.control.Exec(ctx, `DELETE FROM apps WHERE id=$1::uuid`, e.app.ID); err != nil {
		t.Fatal(err)
	}
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.account.ID, Slug: "changes-replacement", RAMMB: 512, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	name := "postgres-changes-" + app.ID
	var feeds []commitwork.ChangeFeed
	if err := json.Unmarshal(cfg.Feeds, &feeds); err != nil {
		t.Fatal(err)
	}
	apply := func(ctx context.Context, source string, _ bool, _ string) ([]byte, error) {
		tx, err := e.customer.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		password, err := commitwork.NewRelayPassword()
		if err != nil {
			return nil, err
		}
		_, err = commitwork.InstallChanges(ctx, tx, commitwork.ChangesInstall{
			SourceID: source, Feeds: feeds, RelayPassword: password, RequireBoundSource: cfg.RestoreSourceID != "",
		})
		if err != nil {
			return nil, err
		}
		return []byte("fixture connection"), tx.Commit(ctx)
	}
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, app.ID, name, cfg, apply); !errors.Is(err, commitwork.ErrDatabaseBound) {
		t.Fatalf("fresh install did not reject the original binding: %v", err)
	}
	reservation, _, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, app.ID)
	if err != nil || reservation.ID == e.source.ID || reservation.Enabled {
		t.Fatalf("expected inactive reserve: %+v, %v", reservation, err)
	}
	cfg.RestoreSourceID = e.source.ID
	driverErr := errors.New("fixture installer failed")
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, app.ID, name, cfg,
		func(context.Context, string, bool, string) ([]byte, error) { return nil, driverErr }); !errors.Is(err, driverErr) {
		t.Fatalf("failed restore: %v", err)
	}
	stillReserved, _, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, app.ID)
	if err != nil || stillReserved.ID != reservation.ID {
		t.Fatalf("failed restore lost the reservation: %+v, %v", stillReserved, err)
	}
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, app.ID, name, cfg, apply); err != nil {
		t.Fatal(err)
	}
	recovered, _, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, app.ID)
	if err != nil || recovered.ID != e.source.ID || !recovered.Enabled {
		t.Fatalf("restore lost the bound source: %+v, %v", recovered, err)
	}
}

func TestSelfManagedChangesStageKeepsLiveQueueUntilActivation(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, true)
	ctx := t.Context()
	_, orig, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	newConfig := orig
	newConfig.QueueName = "replacement-queue"
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, newConfig, nil); err != nil {
		t.Fatal(err)
	}
	source, current, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || !source.Enabled || !current.Connected || current.QueueName != orig.QueueName ||
		current.PendingInstall == nil || current.PendingInstall.QueueName != newConfig.QueueName {
		t.Fatalf("staging changed the live configuration: %+v, %v", current, err)
	}
	if err := e.store.CompleteCommitChangesInstall(ctx, e.account.ID, e.source.ID, uuid.NewString(), nil); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("unrecognized activation: %v", err)
	}
	if err := e.store.CompleteCommitChangesInstall(ctx, e.account.ID, e.source.ID, current.PendingInstall.CaptureID, nil); err != nil {
		t.Fatal(err)
	}
	_, activated, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || activated.QueueName != newConfig.QueueName || activated.PendingInstall != nil || !activated.Connected {
		t.Fatalf("activation did not move the live queue: %+v, %v", activated, err)
	}
	if err := e.store.UninstallCommitChangesSource(ctx, e.account.ID, e.app.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetCommitSourceConnection(ctx, e.account.ID, e.source.ID, []byte("legacy-fixture")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("legacy connection undid uninstall: %v", err)
	}
	if err := e.store.CompleteCommitChangesInstall(ctx, e.account.ID, e.source.ID, activated.CaptureID, []byte("fixture")); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale installer undid pause: %v", err)
	}
}

func TestChangesRejectsStaleProductionDeployment(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, true)
	ctx := t.Context()
	_, cfg, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	create := func() state.Deployment {
		t.Helper()
		d, err := e.store.CreateDeployment(ctx, state.Deployment{
			AppID: e.app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending, Scope: "production", TrafficPercentExplicit: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	serve := func(d state.Deployment) {
		t.Helper()
		if _, err := e.control.Exec(ctx, `UPDATE deployments SET status='superseded',traffic_percent=0
 WHERE app_id=$1 AND id<>$2 AND status='live'`, d.AppID, d.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.control.Exec(ctx, `UPDATE deployments SET status='live',traffic_percent=100 WHERE id=$1`, d.ID); err != nil {
			t.Fatal(err)
		}
	}
	stage := func(d state.Deployment) {
		t.Helper()
		if _, err := e.store.StageCommitChangesDeployment(ctx, e.account.ID, e.app.ID, d.ID, json.RawMessage("null"), false); err != nil {
			t.Fatal(err)
		}
	}

	candidate := create()
	stage(candidate)
	if claims, err := e.store.ClaimCommitChangesDeployments(ctx); err != nil || len(claims) != 0 {
		t.Fatalf("pending capture was claimed: %+v %v", claims, err)
	}
	cfg.DeploymentID, cfg.PollIntervalMS = candidate.ID, 5000
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg, nil); !errors.Is(err, state.ErrCommitChangesDeploymentStale) {
		t.Fatalf("pending deployment setup: %v", err)
	}
	if _, active, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID); err != nil || active.PendingInstall != nil {
		t.Fatalf("pending deployment modified capture: %+v %v", active, err)
	}
	serve(candidate)
	if claims, err := e.store.ClaimCommitChangesDeployments(ctx); err != nil || len(claims) != 1 || claims[0].DeploymentID != candidate.ID {
		t.Fatalf("did not claim the serving deployment: %+v %v", claims, err)
	}
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg, nil); err != nil {
		t.Fatal(err)
	}
	_, staged, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || staged.PendingInstall == nil {
		t.Fatalf("missing pending installation: %+v %v", staged, err)
	}
	withoutTriggers := create()
	serve(withoutTriggers)
	if err := e.store.ClearDeployment(ctx, candidate.ID, e.account.ID); err != nil {
		t.Fatal(err)
	}
	captureID := staged.PendingInstall.CaptureID
	var feeds []commitwork.ChangeFeed
	if err := json.Unmarshal(cfg.Feeds, &feeds); err != nil {
		t.Fatal(err)
	}
	tx, err := e.customer.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := commitwork.InstallChanges(ctx, tx, commitwork.ChangesInstall{
		SourceID: e.source.ID, Feeds: feeds, PreserveRelayPassword: true, CaptureID: captureID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.store.CompleteCommitChangesInstall(ctx, e.account.ID, e.source.ID, captureID, nil); err != nil {
		t.Fatalf("clearing the release under --no-triggers stranded capture: %v", err)
	}

	unchanged := create()
	stage(unchanged)
	serve(unchanged)
	cfg.DeploymentID = unchanged.ID
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg, nil); err != nil {
		t.Fatal(err)
	}
	src, active, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || !src.Enabled || active.CaptureID != captureID || active.PendingInstall != nil {
		t.Fatalf("unchanged redeploy did not reuse capture: %+v %+v %v", src, active, err)
	}

	retirement := create()
	stage(retirement)
	serve(retirement)
	if err := e.store.ReconcileMissingCommitChanges(ctx, e.account.ID, e.app.ID, retirement.ID, nil); err != nil {
		t.Fatal(err)
	}
	src, retired, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || src.Enabled || !retired.Connected || retired.PendingInstall != nil || retired.CaptureID != "" {
		t.Fatalf("retirement should disable delivery and retain the installation: %+v %+v %v", src, retired, err)
	}
	if _, err := e.store.SetCommitSourceEnabled(ctx, e.account.ID, e.source.ID, true); !errors.Is(err, state.ErrCommitChangesInstallRequired) {
		t.Fatalf("direct resume bypassed manifest retirement: %v", err)
	}
	if err := e.store.ReconcileCommitChangesDeployment(ctx, retirement.ID); err != nil {
		t.Fatal(err)
	}
	serve(unchanged)
	if claims, err := e.store.ClaimCommitChangesDeployments(ctx); err != nil || len(claims) != 1 || claims[0].DeploymentID != unchanged.ID {
		t.Fatalf("rollback did not reclaim the restored capture intent: %+v %v", claims, err)
	}
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg, nil); err != nil {
		t.Fatalf("rollback could not reconfigure capture: %v", err)
	}
	src, active, err = e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || !src.Enabled || !active.Connected || active.CaptureID != captureID || active.PendingInstall != nil {
		t.Fatalf("rollback did not resume the previous installation: %+v %+v %v", src, active, err)
	}
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.orders(id,status) VALUES (1,'restored')`); err != nil {
		t.Fatal(err)
	}
	e.makeDue(t)
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if pending := e.pending(t); pending != 0 {
		t.Fatalf("rollback left %d events undelivered", pending)
	}

	// An explicit pause during retirement survives the same rollback.
	pausedRelease := create()
	stage(pausedRelease)
	serve(pausedRelease)
	if err := e.store.ReconcileMissingCommitChanges(ctx, e.account.ID, e.app.ID, pausedRelease.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.SetCommitSourceEnabled(ctx, e.account.ID, e.source.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := e.store.ReconcileCommitChangesDeployment(ctx, pausedRelease.ID); err != nil {
		t.Fatal(err)
	}
	serve(unchanged)
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg, nil); err != nil {
		t.Fatal(err)
	}
	src, active, err = e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || src.Enabled || active.CaptureID != captureID || active.PendingInstall != nil {
		t.Fatalf("rollback overrode the explicit pause: %+v %+v %v", src, active, err)
	}
	if src, err := e.store.SetCommitSourceEnabled(ctx, e.account.ID, e.source.ID, true); err != nil || !src.Enabled {
		t.Fatalf("operator could not resume the restored capture: %+v %v", src, err)
	}

	installer := create()
	stage(installer)
	serve(installer)
	// The worker must still claim an eligible intent after the history
	// entry is cleared and a no-triggers release has taken traffic.
	serve(create())
	if err := e.store.ClearDeployment(ctx, installer.ID, e.account.ID); err != nil {
		t.Fatal(err)
	}
	if claims, err := e.store.ClaimCommitChangesDeployments(ctx); err != nil || len(claims) != 1 || claims[0].DeploymentID != installer.ID {
		t.Fatalf("pending capture was lost after clearing its release: %+v %v", claims, err)
	}
	cfg.DeploymentID, cfg.QueueName = installer.ID, "changed-queue"
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg, nil); err != nil {
		t.Fatal(err)
	}
	_, staged, err = e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || staged.PendingInstall == nil {
		t.Fatalf("changed configuration should stage an install: %+v %v", staged, err)
	}
	retirement = create()
	stage(retirement)
	serve(retirement)
	if err := e.store.CompleteCommitChangesInstall(ctx, e.account.ID, e.source.ID, staged.PendingInstall.CaptureID, nil); !errors.Is(err, state.ErrCommitChangesDeploymentStale) {
		t.Fatalf("a replaced installation activated: %v", err)
	}
	if err := e.store.ReconcileMissingCommitChanges(ctx, e.account.ID, e.app.ID, retirement.ID, nil); err != nil {
		t.Fatal(err)
	}
	src, retired, err = e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil || src.Enabled || retired.Connected || retired.PendingInstall != nil {
		t.Fatalf("retirement reused an ambiguous pending installation: %+v %+v %v", src, retired, err)
	}
}

func TestChangesAdmissionRetriesWhileCaptureInstallHoldsSource(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	install, err := e.control.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = install.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := install.Exec(ctx, `SELECT id FROM commit_sources WHERE id=$1 FOR UPDATE`, e.source.ID); err != nil {
		t.Fatal(err)
	}
	_, err = e.store.AcceptCommitChange(ctx, e.account.ID, e.source.ID, uuid.NewString(),
		"database.orders.insert", json.RawMessage(`{}`), state.Invocation{}, nil)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("held source did not yield a retryable lock conflict: %v", err)
	}
	if _, err := e.control.Exec(ctx, `SELECT id FROM accounts WHERE id=$1 FOR UPDATE NOWAIT`, e.account.ID); err != nil {
		t.Fatalf("source installation kept the account unavailable: %v", err)
	}
}

func TestChangesRecoverPurgedAppSource(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, true)
	ctx := t.Context()
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.orders(id,status) VALUES(1,'first')`); err != nil {
		t.Fatal(err)
	}
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var acceptedEvent string
	if err := e.customer.QueryRow(ctx, `SELECT event_id::text FROM public.gregale_outbox WHERE accepted_at IS NOT NULL`).Scan(&acceptedEvent); err != nil {
		t.Fatal(err)
	}
	original, err := e.store.CommitReceiptByEvent(ctx, e.account.ID, e.source.ID, acceptedEvent)
	if err != nil {
		t.Fatal(err)
	}
	_, cfg, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Leave one accepted event without its database checkpoint, plus one
	// pending event that still needs admission after the replacement.
	if _, err := e.customer.Exec(ctx, `UPDATE public.gregale_outbox SET accepted_at=NULL,receipt_id=NULL,invocation_id=NULL;
 INSERT INTO public.orders(id,status) VALUES(2,'pending')`); err != nil {
		t.Fatal(err)
	}
	if err := e.store.DeleteApp(ctx, e.app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.control.Exec(ctx, `UPDATE apps SET delete_grace_until=now(),purge_claimed_at=now() WHERE id=$1::uuid`, e.app.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.store.DeleteAppPermanently(ctx, e.app.ID); err != nil {
		t.Fatal(err)
	}
	source, err := e.store.CommitSourceByID(ctx, e.account.ID, e.source.ID)
	if err != nil || source.Enabled || source.AppID != "" {
		t.Fatalf("purge did not detach and pause source: %+v err=%v", source, err)
	}
	receipt, err := e.store.CommitReceiptByEvent(ctx, e.account.ID, e.source.ID, acceptedEvent)
	if err != nil || receipt.ID != original.ID {
		t.Fatalf("purge changed receipt: %+v err=%v", receipt, err)
	}
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.account.ID, Slug: e.app.Slug, RAMMB: 512, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateQueueBinding(ctx, state.QueueBinding{AccountID: e.account.ID, AppID: app.ID,
		Name: cfg.QueueName, QueueName: cfg.QueueName, Mode: "pull", WorkloadClass: state.WorkloadClassWorker, Enabled: true, MaxConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
	cfg.RestoreSourceID = e.source.ID
	name := "postgres-changes-" + app.ID
	if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, app.ID, name, cfg, nil); err != nil {
		t.Fatal(err)
	}
	restored, config, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, app.ID)
	if err != nil || restored.ID != e.source.ID || config.Connected || config.PendingInstall == nil {
		t.Fatalf("restore lost the identity or retained the old credential: %+v %+v err=%v", restored, config, err)
	}
	sealed, err := commitwork.SealConnection(e.manager.Identities[0].Recipient(), restored.ID, "postgres://relay:pw@db.example.com/shop?sslmode=verify-full")
	if err != nil {
		t.Fatal(err)
	}
	captureID := config.PendingInstall.CaptureID
	if _, err := e.customer.Exec(ctx, `UPDATE public.gregale_commit_binding SET changes_capture_id=$1::uuid WHERE singleton`, captureID); err != nil {
		t.Fatal(err)
	}
	if err := e.store.CompleteCommitChangesInstall(ctx, e.account.ID, restored.ID, captureID, sealed); err != nil {
		t.Fatal(err)
	}
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var checkpoint string
	if err := e.customer.QueryRow(ctx, `SELECT receipt_id::text FROM public.gregale_outbox WHERE event_id=$1::uuid`, acceptedEvent).Scan(&checkpoint); err != nil || checkpoint != original.ID {
		t.Fatalf("accepted row did not recover its checkpoint: %s, %v", checkpoint, err)
	}
	if got := e.pending(t); got != 0 {
		t.Fatalf("%d rows still pending after restoring the source", got)
	}
	var paidReceipts int
	if err := e.control.QueryRow(ctx, `SELECT COALESCE((SELECT receipt_count FROM commit_receipt_account_usage WHERE account_id=$1::uuid),0)`, e.account.ID).Scan(&paidReceipts); err != nil || paidReceipts != 0 {
		t.Fatalf("Postgres Changes consumed ordinary receipt quota: %d, %v", paidReceipts, err)
	}
	var count int
	if err := e.control.QueryRow(ctx, `SELECT count(*) FROM invocations WHERE app_id=$1::uuid`, app.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("replacement app got %d invocations, want one: %v", count, err)
	}
}

func TestCommitRelayReservedConnectionDefersToGeneralWorker(t *testing.T) {
	e := newChangesEnv(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	var checked, due time.Time
	if err := e.control.QueryRow(ctx, `UPDATE commit_sources SET
		last_checked_at=statement_timestamp()-interval '2 minutes',
		relay_next_poll_at=statement_timestamp()-interval '1 second'
		WHERE id=$1::uuid AND relay_status='healthy'
		RETURNING last_checked_at,relay_next_poll_at`, e.source.ID).Scan(&checked, &due); err != nil {
		t.Fatal(err)
	}
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.orders VALUES (1,'deferred',NULL)`); err != nil {
		t.Fatal(err)
	}
	open := e.manager.Open
	e.manager.Open = func(ctx context.Context, raw string, policy commitwork.NetworkPolicy) (*pgxpool.Pool, error) {
		timer := time.NewTimer(100 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return open(ctx, raw, policy)
		}
	}
	var status string
	var accepted int
	e.manager.Report = func(_ string, code string, n int) { status, accepted = code, n }
	reserved, err := e.store.ClaimHealthyCommitRelaySources(ctx, 1, state.CommitRelaySourceLease)
	if err != nil || len(reserved) != 1 {
		t.Fatalf("reserved claim: %d %v", len(reserved), err)
	}
	e.manager.pollSource(ctx, reserved[0], 25*time.Millisecond)
	if status != "reserved_connect_deferred" || accepted != 0 || e.pending(t) != 1 {
		t.Fatalf("reservation completion: status=%s accepted=%d", status, accepted)
	}
	var afterChecked, afterDue time.Time
	var backoff int
	if err := e.control.QueryRow(ctx, `SELECT last_checked_at,relay_next_poll_at,relay_poll_backoff_ms,relay_status
		FROM commit_sources WHERE id=$1::uuid`, e.source.ID).Scan(&afterChecked, &afterDue, &backoff, &status); err != nil {
		t.Fatal(err)
	}
	if !checked.Equal(afterChecked) || !due.Equal(afterDue) || backoff != 0 || status != "healthy" {
		t.Fatalf("handoff changed the poll schedule or observation: due=%v checked=%v backoff=%d status=%s", afterDue, afterChecked, backoff, status)
	}
	if claims, err := e.store.ClaimHealthyCommitRelaySources(ctx, 1, state.CommitRelaySourceLease); err != nil || len(claims) != 0 {
		t.Fatalf("reserved worker reclaimed the deferred source: %d %v", len(claims), err)
	}
	general, err := e.store.ClaimCommitRelaySources(ctx, 1, state.CommitRelaySourceLease)
	if err != nil || len(general) != 1 {
		t.Fatalf("general claim: %d %v", len(general), err)
	}
	if deferred, err := e.store.DeferCommitRelaySource(ctx, reserved[0]); err != nil || deferred {
		t.Fatalf("stale reservation changed the general worker's lease: %t %v", deferred, err)
	}
	e.manager.pollSource(ctx, general[0], 0)
	if status != "healthy" || accepted != 1 || e.pending(t) != 0 {
		t.Fatalf("general worker did not complete the event: status=%s accepted=%d", status, accepted)
	}
}

func TestCommitRelayAdaptiveReservedDeadline(t *testing.T) {
	manager := Manager{ReservedConnectBudget: FastReservedConnectBudget}
	for _, c := range []struct {
		cap      time.Duration
		observed int32
		want     time.Duration
	}{
		{0, 1250, 750 * time.Millisecond},
		{DefaultAdaptiveReservedConnectMax, 0, 750 * time.Millisecond},
		{DefaultAdaptiveReservedConnectMax, 500, 750 * time.Millisecond},
		{DefaultAdaptiveReservedConnectMax, 1250, 1500 * time.Millisecond},
		{DefaultAdaptiveReservedConnectMax, 1800, 2 * time.Second},
		{DefaultAdaptiveReservedConnectMax, 5000, 2 * time.Second},
		{1600 * time.Millisecond, 500, 750 * time.Millisecond},
		{1600 * time.Millisecond, 1258, 1508 * time.Millisecond},
		{1600 * time.Millisecond, 1800, 1600 * time.Millisecond},
		{750 * time.Millisecond, 1250, 750 * time.Millisecond},
	} {
		manager.AdaptiveReservedConnectMax = c.cap
		if got := manager.reservedConnectDeadline(c.observed); got != c.want {
			t.Fatalf("deadline with %s cap and %d ms observed: got %s, want %s", c.cap, c.observed, got, c.want)
		}
	}
}

func TestCommitRelayPollsHealthySourceWhileAnotherWaits(t *testing.T) {
	e := newChangesEnv(t, true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	slow, err := e.store.CreateCommitSource(ctx, state.CommitSource{AccountID: e.account.ID, AppID: e.app.ID, Name: "slow-outbox"})
	if err != nil {
		t.Fatal(err)
	}
	const slowURL = "postgres://relay:fixture@slow.example.com/shop?sslmode=verify-full"
	sealed, err := commitwork.SealConnection(e.manager.Identities[0].Recipient(), slow.ID, slowURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetCommitSourceConnection(ctx, e.account.ID, slow.ID, sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := e.control.Exec(ctx, `UPDATE commit_sources SET relay_next_poll_at=clock_timestamp()+interval '1 hour' WHERE id=$1::uuid`, e.source.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.orders VALUES (1, 'new', NULL)`); err != nil {
		t.Fatal(err)
	}

	slowStarted := make(chan struct{}, 1)
	releaseSlow := make(chan struct{})
	open := e.manager.Open
	e.manager.Open = func(ctx context.Context, url string, policy commitwork.NetworkPolicy) (*pgxpool.Pool, error) {
		if url != slowURL {
			return open(ctx, url, policy)
		}
		select {
		case slowStarted <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case <-releaseSlow:
			return nil, errors.New("fixture database unavailable")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	type pollReport struct {
		source, status string
		accepted       int
	}
	reports := make(chan pollReport, 16)
	e.manager.Report = func(source, status string, accepted int) {
		reports <- pollReport{source, status, accepted}
	}
	done := make(chan error, 1)
	go func() { done <- e.manager.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, ctx.Err()) {
			t.Errorf("relay shutdown: %v", err)
		}
	}()
	select {
	case <-slowStarted:
	case <-ctx.Done():
		t.Fatal("relay never started polling the slow source")
	}
	e.makeDue(t)
	select {
	case got := <-reports:
		if got != (pollReport{e.source.ID, "healthy", 1}) {
			t.Fatalf("first completed poll while slow source was blocked: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("healthy source did not finish while the slow source was blocked")
	}
	if claimed, err := e.store.ClaimCommitRelaySources(ctx, 2, state.CommitRelaySourceLease); err != nil || len(claimed) != 0 {
		t.Fatalf("another scheduler could claim the active slow source or the rescheduled healthy source: %d, %v", len(claimed), err)
	}
	close(releaseSlow)
	select {
	case got := <-reports:
		if got != (pollReport{slow.ID, "database_unavailable", 0}) {
			t.Fatalf("slow poll report: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("slow source did not record its failed poll")
	}
	var backoffMS, delayMS int64
	if err := e.control.QueryRow(ctx, `SELECT relay_poll_backoff_ms,
 (extract(epoch FROM relay_next_poll_at-last_checked_at)*1000)::bigint FROM commit_sources WHERE id=$1::uuid`, slow.ID).Scan(&backoffMS, &delayMS); err != nil {
		t.Fatal(err)
	}
	backoff, delay := time.Duration(backoffMS)*time.Millisecond, time.Duration(delayMS)*time.Millisecond
	if backoff != relayMinBackoff || delay != 5*time.Second+relayMinBackoff {
		t.Fatalf("failed poll backoff=%v next delay=%v", backoff, delay)
	}
}

func TestCommitRelayBackoffGrowsCapsAndResets(t *testing.T) {
	source := state.CommitRelaySource{CommitSource: state.CommitSource{ID: "first-source"}, PollBackoffMS: 5_000}
	if got := sourceBackoff(source, "database_unavailable", false, true); got != 10*time.Second {
		t.Fatalf("second failure backoff=%v", got)
	}
	source.PollBackoffMS = 160_000
	ceiling := sourceBackoff(source, "database_unavailable", false, true)
	if ceiling < relayTransportCeiling-relayTransportSpread || ceiling > relayTransportCeiling {
		t.Fatalf("transport backoff outside bounded range: %v", ceiling)
	}
	source.PollBackoffMS = int(ceiling.Milliseconds())
	if got := sourceBackoff(source, "database_unavailable", true, true); got != ceiling {
		t.Fatalf("transport ceiling changed on a subsequent failure: %v vs %v", got, ceiling)
	}
	source.ID = "second-source"
	if got := sourceBackoff(source, "database_unavailable", false, true); got == ceiling {
		t.Fatalf("transport ceilings did not spread across sources: %v", got)
	}
	source.PollBackoffMS = 160_000
	if got := sourceBackoff(source, "database_unavailable", false, false); got != relayMaxBackoff {
		t.Fatalf("unclassified database failure backoff=%v", got)
	}
	if got := sourceBackoff(source, "handoff_pending", true, false); got != relayMaxBackoff {
		t.Fatalf("timed-out poll backoff=%v", got)
	}
	if got := sourceBackoff(source, "healthy", false, false); got != 0 {
		t.Fatalf("healthy poll backoff=%v", got)
	}
}

func TestCommitRelayReportsSchemaRejection(t *testing.T) {
	e := newChangesEnv(t, true)
	ctx := t.Context()
	rejected, unrecognized := uuid.NewString(), uuid.NewString()
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.gregale_outbox(event_id,event_type,payload,blocked_code)
 VALUES ($1,'order.created','{}','event_schema_rejected'), ($2,'order.created','{}','unrecognized_reason')`, rejected, unrecognized); err != nil {
		t.Fatal(err)
	}
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	items, err := e.store.ListCommitBlockedEvents(ctx, e.account.ID, e.source.ID)
	if err != nil {
		t.Fatal(err)
	}
	codes := make(map[string]string)
	for _, item := range items {
		codes[item.EventID] = item.Code
	}
	if codes[rejected] != "event_schema_rejected" || codes[unrecognized] != "blocked" {
		t.Fatalf("unexpected blocked reason codes: %+v", codes)
	}
}

func TestChangesSourceDeliversToWorkerQueue(t *testing.T) {
	e := newChangesEnv(t, true)
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO public.orders VALUES (1, 'new', 'hidden')`,
		`UPDATE public.orders SET status = 'paid' WHERE id = 1`,
	} {
		if _, err := e.customer.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.pending(t); n != 0 {
		t.Fatalf("%d changes left in the outbox after a tick", n)
	}
	rows, err := e.control.Query(ctx, `SELECT source, queue_name, queue_binding_id IS NOT NULL, payload FROM invocations
 WHERE app_id = $1::uuid ORDER BY created_at, id`, e.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var types []string
	for rows.Next() {
		var source, queue string
		var bound bool
		var payload []byte
		if err := rows.Scan(&source, &queue, &bound, &payload); err != nil {
			t.Fatal(err)
		}
		if source != string(state.InvocationQueue) || queue != "order-changes" || !bound {
			t.Fatalf("delivered as source=%q queue=%q bound=%v", source, queue, bound)
		}
		if strings.Contains(string(payload), "hidden") {
			t.Fatalf("payload leaks a column that is not allowlisted: %s", payload)
		}
		var env struct {
			Source string          `json:"source"`
			Type   string          `json:"type"`
			Data   json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(payload, &env); err != nil || env.Source != "gregale.commit."+e.source.ID {
			t.Fatalf("envelope %s (%v)", payload, err)
		}
		types = append(types, env.Type)
	}
	if strings.Join(types, ",") != "database.orders.insert,database.orders.update" {
		t.Fatalf("delivered %v", types)
	}

	// Inside the poll interval the source is not touched; after it, it is.
	if _, err := e.customer.Exec(ctx, `DELETE FROM public.orders WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.pending(t); n != 1 {
		t.Fatalf("source polled inside its interval: %d pending", n)
	}
	e.makeDue(t)
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.pending(t); n != 0 {
		t.Fatalf("source not polled after its interval: %d pending", n)
	}
}

func TestChangesSourceWaitsForQueueBindingAndRefusesGenericEvents(t *testing.T) {
	e := newChangesEnv(t, false)
	ctx := t.Context()
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.orders VALUES (1, 'new', NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	// Without the binding the change is retried, not blocked.
	var blocked *string
	if err := e.customer.QueryRow(ctx, `SELECT blocked_code FROM public.gregale_outbox`).Scan(&blocked); err != nil {
		t.Fatal(err)
	}
	if blocked != nil || e.pending(t) != 1 {
		t.Fatalf("missing binding blocked the change (%v) or dropped it", blocked)
	}
	// Every poll says so, also the ones between retries, which claim nothing.
	var reports []string
	e.manager.Report = func(_, code string, _ int) { reports = append(reports, code) }
	if _, err := e.customer.Exec(ctx, `UPDATE public.gregale_outbox SET next_attempt_at = clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		e.makeDue(t)
		if err := e.manager.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		if src, _, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID); err != nil || src.RelayStatus != "handoff_pending" {
			t.Fatalf("relay status = %q, %v; want handoff_pending", src.RelayStatus, err)
		}
	}
	if len(reports) != 2 || reports[0] != relayQueueUnbound || reports[1] != relayQueueUnbound {
		t.Fatalf("reports = %v, want %s twice", reports, relayQueueUnbound)
	}
	// A changes source never takes events through the generic path.
	inv := state.Invocation{AccountID: e.account.ID, AppID: e.app.ID, Source: state.InvocationAsyncInvoke, DueAt: time.Now()}
	if _, err := e.store.AcceptCommitEvent(ctx, e.account.ID, e.source.ID, uuid.NewString(), "x", json.RawMessage(`{}`), inv, 100); err == nil {
		t.Fatal("generic acceptance took an event for a changes source")
	}
	if _, err := e.store.CreateQueueBinding(ctx, state.QueueBinding{AccountID: e.account.ID, AppID: e.app.ID, Name: "order-changes",
		QueueName: "order-changes", Mode: "pull", WorkloadClass: state.WorkloadClassWorker, Enabled: true, MaxConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.customer.Exec(ctx, `UPDATE public.gregale_outbox SET next_attempt_at = clock_timestamp()`); err != nil {
		t.Fatal(err)
	}
	e.makeDue(t)
	if err := e.manager.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.pending(t); n != 0 {
		t.Fatalf("change not delivered once the binding exists: %d pending", n)
	}
	if src, _, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID); err != nil || src.RelayStatus != "healthy" {
		t.Fatalf("relay status after delivery = %q, %v", src.RelayStatus, err)
	}
	// The receipt replays unchanged.
	var event string
	if err := e.customer.QueryRow(ctx, `SELECT event_id::text FROM public.gregale_outbox`).Scan(&event); err != nil {
		t.Fatal(err)
	}
	first, err := e.store.CommitReceiptByEvent(ctx, e.account.ID, e.source.ID, event)
	if err != nil || first.InvocationID == "" {
		t.Fatalf("receipt %+v (%v)", first, err)
	}
	var kind string
	var data []byte
	if err := e.customer.QueryRow(ctx, `SELECT event_type, payload FROM public.gregale_outbox WHERE event_id = $1::uuid`, event).Scan(&kind, &data); err != nil {
		t.Fatal(err)
	}
	again, err := e.store.AcceptCommitChange(ctx, e.account.ID, e.source.ID, event, kind, data, state.Invocation{}, nil)
	if err != nil || again.ID != first.ID || again.InvocationID != first.InvocationID {
		t.Fatalf("replay %+v, first %+v (%v)", again, first, err)
	}
	if _, err := e.store.AcceptCommitChange(ctx, e.account.ID, e.source.ID, event, kind, json.RawMessage(`{"changed":true}`), state.Invocation{}, nil); err == nil {
		t.Fatal("a changed payload replayed under the same event id")
	}
}

func TestChangesQueueAndCaptureFollowProductionActivation(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "1")
	e := newChangesEnv(t, false)
	ctx := t.Context()
	manifest := e.app.Manifest
	manifest.ExecutionMode = api.ExecutionModeWorker
	if _, err := e.store.UpdateApp(ctx, e.app.ID, state.UpdateAppParams{Manifest: &manifest}); err != nil {
		t.Fatal(err)
	}
	_, initial, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	stage := func(cfg state.CommitChangesConfig) state.Deployment {
		t.Helper()
		d, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: e.app.ID, Kind: state.DeploymentKindTarball,
			Status: state.DeployPending, Scope: "production", TrafficPercentExplicit: true})
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(map[string]any{"queue_name": cfg.QueueName, "queue_bindings": []state.QueueBinding{
			{Name: "orders", QueueName: cfg.QueueName, Mode: "pull", WorkloadClass: state.WorkloadClassWorker, Enabled: true, MaxConcurrency: 1},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.StageCommitChangesDeployment(ctx, e.account.ID, e.app.ID, d.ID, body, false); err != nil {
			t.Fatal(err)
		}
		return d
	}
	promote := func(d state.Deployment, cfg state.CommitChangesConfig) string {
		t.Helper()
		if _, err := e.control.Exec(ctx, `UPDATE deployments SET status='superseded', traffic_percent=0
 WHERE app_id=$1 AND id<>$2 AND status='live'`, e.app.ID, d.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := e.control.Exec(ctx, `UPDATE deployments SET status='live', traffic_percent=100 WHERE id=$1`, d.ID); err != nil {
			t.Fatal(err)
		}
		cfg.DeploymentID = d.ID
		if err := e.store.ConfigureCommitChangesSource(ctx, e.account.ID, e.app.ID, e.source.Name, cfg, nil); err != nil {
			t.Fatal(err)
		}
		_, current, err := e.store.CommitChangesSourceForApp(ctx, e.account.ID, e.app.ID)
		if err != nil || current.PendingInstall == nil {
			t.Fatalf("pending capture = %+v, %v", current, err)
		}
		return current.PendingInstall.CaptureID
	}
	install := func(captureID string, raw json.RawMessage) {
		t.Helper()
		var feeds []commitwork.ChangeFeed
		if err := json.Unmarshal(raw, &feeds); err != nil {
			t.Fatal(err)
		}
		tx, err := e.customer.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := commitwork.InstallChanges(ctx, tx, commitwork.ChangesInstall{
			SourceID: e.source.ID, Feeds: feeds, PreserveRelayPassword: true, CaptureID: captureID,
		}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	complete := func(captureID string) {
		t.Helper()
		if err := e.store.CompleteCommitChangesInstall(ctx, e.account.ID, e.source.ID, captureID, nil); err != nil {
			t.Fatal(err)
		}
	}
	requireQueue := func(want string) {
		t.Helper()
		var bound string
		err := e.control.QueryRow(ctx, `SELECT COALESCE((SELECT queue_name FROM queue_bindings WHERE app_id=$1 AND enabled),'')`, e.app.ID).Scan(&bound)
		if err != nil || bound != want {
			t.Fatalf("enabled queue = %q, want %q, err = %v", bound, want, err)
		}
	}

	original := stage(initial)
	firstID := promote(original, initial)
	requireQueue("")
	install(firstID, initial.Feeds)
	complete(firstID)
	requireQueue(initial.QueueName)
	if _, err := e.customer.Exec(ctx, `INSERT INTO public.orders(id,status,secret) VALUES (1,'original','private')`); err != nil {
		t.Fatal(err)
	}

	candidateConfig := initial
	candidateConfig.QueueName = "candidate-queue"
	candidateConfig.Feeds = json.RawMessage(`[{"name":"orders","table":"public.orders","columns":["id","status","secret"]}]`)
	unapproved := stage(candidateConfig)
	requireQueue(initial.QueueName)
	staleID := promote(unapproved, candidateConfig)
	install(staleID, candidateConfig.Feeds)
	if _, err := e.customer.Exec(ctx, `UPDATE public.orders SET status='superseded' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	requireQueue(initial.QueueName)
	replacementConfig := initial
	replacementConfig.QueueName = "replacement-queue"
	replacement := stage(replacementConfig)
	replacementID := promote(replacement, replacementConfig)
	if err := e.store.CompleteCommitChangesInstall(ctx, e.account.ID, e.source.ID, staleID, nil); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale capture activation returned %v", err)
	}
	install(replacementID, replacementConfig.Feeds)
	complete(replacementID)
	requireQueue(replacementConfig.QueueName)
	if _, err := e.customer.Exec(ctx, `UPDATE public.orders SET status='replacement' WHERE id=1`); err != nil {
		t.Fatal(err)
	}

	for range 3 {
		e.makeDue(t)
		if err := e.manager.Tick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var accepted, blocked int
	if err := e.customer.QueryRow(ctx, `SELECT count(*) FILTER(WHERE accepted_at IS NOT NULL),
 count(*) FILTER(WHERE blocked_code='capture_superseded' AND changes_capture_id=$1::uuid)
 FROM public.gregale_outbox`, staleID).Scan(&accepted, &blocked); err != nil || accepted != 2 || blocked != 1 {
		t.Fatalf("approved rows = %d, superseded = %d, err = %v", accepted, blocked, err)
	}
	var leaked bool
	if err := e.control.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM commit_receipts
 WHERE source_id=$1 AND payload::text LIKE '%private%')`, e.source.ID).Scan(&leaked); err != nil || leaked {
		t.Fatalf("superseded column reached Commit receipts = %v with err = %v", leaked, err)
	}

	rollbackID := promote(original, initial)
	requireQueue(replacementConfig.QueueName)
	install(rollbackID, initial.Feeds)
	complete(rollbackID)
	requireQueue(initial.QueueName)
}
