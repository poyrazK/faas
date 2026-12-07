package managedpg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

func openMigrationRehearsalTest(t *testing.T) (*pgxpool.Pool, testMigrationDatabases) {
	t.Helper()
	dsn := os.Getenv("TEST_POSTGRES_REHEARSAL_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL server with TLS and a superuser login")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || cfg.ConnConfig.TLSConfig == nil || (cfg.ConnConfig.Host != "127.0.0.1" && cfg.ConnConfig.Host != "localhost") {
		t.Fatal("test database must be disposable loopback PostgreSQL with TLS")
	}
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := pgx.Identifier{"runs_" + strings.ReplaceAll(uuid.NewString(), "-", "")}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	catalogConfig := cfg.Copy()
	catalogConfig.ConnConfig.RuntimeParams["search_path"] = schema
	catalog, err := pgxpool.NewWithConfig(ctx, catalogConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(catalog.Close)
	applyRehearsalTestMigration(t, catalog, "20261129232821100_managed_postgres_migration_rehearsals.sql")
	applyRehearsalTestMigration(t, catalog, "20261129232821600_postgres_rehearsal_tested_major.sql")
	applyRehearsalTestMigration(t, catalog, "20261207154644200_postgres_migration_traffic_results.sql")
	return catalog, testMigrationDatabases{admin, cfg.ConnConfig.Host, cfg.ConnConfig.Port}
}

func applyRehearsalTestMigration(t *testing.T, catalog *pgxpool.Pool, name string) {
	t.Helper()
	dbMigration, err := migrations.FS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(dbMigration), "-- +goose Down")
	if _, err := catalog.Exec(t.Context(), up); err != nil {
		t.Fatal(err)
	}
}

func TestManagedMigrationRehearsal(t *testing.T) {
	catalog, backend := openMigrationRehearsalTest(t)
	ctx := t.Context()
	store := NewMigrationRehearsalStore(catalog)
	worker := MigrationRehearsalWorker{Store: store, Databases: backend, Ownership: func(ctx context.Context, _ string) (context.Context, error) {
		return ctx, nil
	}, Logger: slog.Default()}
	var databases []string
	defer func() {
		for _, id := range databases {
			_, _ = backend.DeleteMigrationRehearsalDatabase(context.Background(), "", id)
		}
	}()
	account, app := uuid.NewString(), uuid.NewString()
	admit := func() error { return nil }
	plan := api.PostgresMigrationRehearsalRequest{
		AttemptID: uuid.NewString(), SourceDatabaseID: uuid.NewString(), BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40),
		BaseMigrations: []string{"CREATE TABLE orders(id int primary key, fulfillment_note text);"},
		FixtureSQL:     "INSERT INTO orders VALUES (1, 'synthetic');",
		HeadMigrations: []string{"ALTER TABLE orders RENAME COLUMN fulfillment_note TO shipping_note;"},
		BaseSmokeSQL:   "SELECT fulfillment_note = 'synthetic' FROM orders WHERE id = 1",
		HeadSmokeSQL:   "SELECT shipping_note = 'synthetic' FROM orders WHERE id = 1",
	}
	start := func(p api.PostgresMigrationRehearsalRequest) api.PostgresMigrationRehearsal {
		t.Helper()
		result, err := store.Start(ctx, account, app, p, admit)
		if err != nil {
			t.Fatal(err)
		}
		databases = append(databases, result.DatabaseID)
		return result
	}
	read := func(id string) api.PostgresMigrationRehearsal {
		t.Helper()
		result, err := store.Get(ctx, account, app, id)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := start(plan)
	if first.ExpiresAt.Sub(first.CreatedAt) != api.PostgresMigrationRehearsalQueueTTL {
		t.Fatalf("queued expiry: %+v", first)
	}
	noReadmission := func() error { return errors.New("replay must not recheck the binding") }
	if retry, err := store.Start(ctx, account, app, plan, noReadmission); err != nil || retry.DatabaseID != first.DatabaseID {
		t.Fatalf("retry got %+v, %v", retry, err)
	}
	changed := plan
	changed.HeadSHA = strings.Repeat("c", 40)
	if _, err := store.Start(ctx, account, app, changed, noReadmission); !errors.Is(err, ErrMigrationRehearsalConflict) {
		t.Fatalf("existing attempt accepted different inputs: %v", err)
	}
	if _, err := store.Get(ctx, uuid.NewString(), app, first.RunID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("another account read a run: %v", err)
	}
	// Give the queued receipt a short time left. Claiming it must grant a
	// fresh execution window and move the cleanup deadline with it.
	if _, err := catalog.Exec(ctx, "UPDATE managed_postgres_migration_rehearsals SET expires_at=now()+interval '1 minute', cleanup_after=now()+interval '1 minute' WHERE run_id=$1", first.RunID); err != nil {
		t.Fatal(err)
	}
	claimedAfter := time.Now()
	if err := worker.executeNext(ctx); err != nil {
		t.Fatal(err)
	}
	failed := read(first.RunID)
	if remaining := failed.ExpiresAt.Sub(claimedAfter); remaining < api.PostgresMigrationRehearsalExecutionTTL-time.Second || remaining > api.PostgresMigrationRehearsalExecutionTTL+time.Minute {
		t.Fatalf("claim did not set a fresh execution deadline: %v", remaining)
	}
	if failed.Status != "failed" || failed.Step != "base_smoke" || failed.BaseSmoke == nil || failed.BaseSmoke.SQLState != "42703" || failed.HeadSmoke == nil || failed.HeadSmoke.Status != "passed" {
		t.Fatalf("rename: %+v", failed)
	}
	if err := worker.cleanup(ctx); err != nil || read(first.RunID).CleanedAt == nil {
		t.Fatalf("failed run cleanup did not finish: %v", err)
	}
	changed.AttemptID = uuid.NewString()
	changed.HeadMigrations = []string{"BEGIN; ALTER TABLE orders ADD COLUMN shipping_note text; UPDATE orders SET shipping_note = fulfillment_note; COMMIT;"}
	second := start(changed)
	if second.DatabaseID == first.DatabaseID {
		t.Fatal("new attempt reused the database")
	}
	if err := worker.executeNext(ctx); err != nil {
		t.Fatal(err)
	}
	if result := read(second.RunID); result.Status != "passed" || result.BaseSmoke == nil || result.HeadSmoke == nil {
		t.Fatalf("additive migration: %+v", result)
	}
	if err := worker.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	transient := changed
	transient.AttemptID = uuid.NewString()
	transient.HeadMigrations = append(slices.Clone(transient.HeadMigrations), `CREATE FUNCTION unavailable() RETURNS boolean LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'fixture connection unavailable' USING ERRCODE = '08006';
END;
$$;`)
	transient.HeadSmokeSQL = "SELECT unavailable()"
	third := start(transient)
	if err := worker.executeNext(ctx); err != nil {
		t.Fatal(err)
	}
	if result := read(third.RunID); result.Status != "failed" || result.Code != "rehearsal_unavailable" ||
		result.Step != "candidate_smoke" || result.HeadSmoke == nil || result.HeadSmoke.SQLState != "08006" || !retryableMigrationExecution(result) {
		t.Fatalf("temporary smoke failure became terminal: %+v", result)
	}
	if err := worker.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	mixed := transient
	mixed.AttemptID = uuid.NewString()
	mixed.BaseSmokeSQL = "SELECT false"
	unfinished := changed
	unfinished.AttemptID = uuid.NewString()
	unfinished.HeadMigrations = []string{"BEGIN; CREATE TABLE candidate_marker(id int);"}
	unfinished.HeadSmokeSQL = "SELECT id = 1 FROM orders WHERE id = 1"
	for _, tc := range []struct {
		name, code, step string
		request          api.PostgresMigrationRehearsalRequest
	}{
		{"definitive smoke failure", "runtime_incompatible", "base_smoke", mixed},
		{"unfinished migration transaction", "migration_transaction_open", "candidate_migrations", unfinished},
	} {
		run := start(tc.request)
		if err := worker.executeNext(ctx); err != nil {
			t.Fatal(err)
		}
		if result := read(run.RunID); result.Status != "failed" || result.Code != tc.code || result.Step != tc.step || retryableMigrationExecution(result) {
			t.Fatalf("%s: %+v", tc.name, result)
		}
		if err := worker.cleanup(ctx); err != nil {
			t.Fatal(err)
		}
	}
	changed.AttemptID = uuid.NewString()
	interrupted := start(changed)
	if _, err := store.claim(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.CreateMigrationRehearsalDatabase(ctx, account, plan.SourceDatabaseID, interrupted.DatabaseID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.Exec(ctx, `UPDATE managed_postgres_migration_rehearsals SET expires_at=$2, cleanup_after=$2 WHERE run_id=$1`, interrupted.RunID, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := worker.cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	if result := read(interrupted.RunID); result.Status != "expired" || result.CleanedAt == nil || result.Code != "rehearsal_expired" {
		t.Fatalf("interrupted attempt: %+v", result)
	}
	var exists bool
	if err := backend.admin.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_database WHERE datname=$1)", testMigrationDatabaseName(interrupted.DatabaseID)).Scan(&exists); err != nil || exists {
		t.Fatalf("expired database remains: %t, %v", exists, err)
	}
}

type testMigrationDatabases struct {
	admin *pgxpool.Pool
	host  string
	port  uint16
}

func testMigrationDatabaseName(id string) string { return "r_" + strings.ReplaceAll(id, "-", "") }

func (d testMigrationDatabases) CreateMigrationRehearsalDatabase(ctx context.Context, _, _, id string, _ int64) (managedpostgres.Database, error) {
	db := testMigrationDatabaseName(id)
	if _, err := d.admin.Exec(ctx, fmt.Sprintf("CREATE ROLE %s_ddl LOGIN PASSWORD 'fixture'; CREATE ROLE %s_app LOGIN PASSWORD 'fixture';", db, db)); err != nil {
		return managedpostgres.Database{}, err
	}
	if _, err := d.admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s OWNER %s_ddl", db, db)); err != nil {
		return managedpostgres.Database{}, err
	}
	if err := d.WithMigrationRehearsalCredential(ctx, "", id, managedpostgres.CredentialMigration, func(m managedpostgres.CredentialMaterial) error {
		dsn := fmt.Sprintf("postgres://%s:fixture@%s:%d/%s?sslmode=require", m.Username, d.host, d.port, m.Database)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return err
		}
		defer conn.Close(ctx)
		_, err = conn.Exec(ctx, "ALTER DEFAULT PRIVILEGES GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO "+db+"_app")
		return err
	}); err != nil {
		return managedpostgres.Database{}, err
	}
	return managedpostgres.Database{ID: id, State: managedpostgres.StateReady, Spec: managedpostgres.Spec{PostgresMajor: 16}}, nil
}

func (d testMigrationDatabases) WithMigrationRehearsalCredential(_ context.Context, _, id string, role managedpostgres.CredentialAccess, use func(managedpostgres.CredentialMaterial) error) error {
	db := testMigrationDatabaseName(id)
	user := db + "_app"
	if role == managedpostgres.CredentialMigration {
		user = db + "_ddl"
	}
	return use(managedpostgres.CredentialMaterial{ProviderIdentityID: user, Username: user, Password: "fixture", Database: db, TLSMode: "require",
		Endpoints: []managedpostgres.Endpoint{{Role: managedpostgres.EndpointDirect, Host: d.host, Port: d.port}}})
}

func (d testMigrationDatabases) DeleteMigrationRehearsalDatabase(ctx context.Context, _, id string) (bool, error) {
	db := testMigrationDatabaseName(id)
	if _, err := d.admin.Exec(ctx, "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)"); err != nil {
		return false, err
	}
	_, err := d.admin.Exec(ctx, "DROP ROLE IF EXISTS "+db+"_ddl, "+db+"_app")
	return err == nil, err
}
