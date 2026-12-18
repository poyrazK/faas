//go:build !no_pg

package migrations_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

func TestRollbackUpgradeHandoff(t *testing.T) {
	pool := pgtest.Open(t)
	ctx := t.Context()
	exec := func(sql string) pgconn.CommandTag {
		t.Helper()
		tag, err := pool.Exec(ctx, sql)
		if err != nil {
			t.Fatal(err)
		}
		return tag
	}
	migrationSQL := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		return up
	}
	apply := func(name string) {
		t.Helper()
		exec(migrationSQL(name))
	}
	expectGuard := func(sql, name string) {
		t.Helper()
		_, err := pool.Exec(ctx, sql)
		var problem *pgconn.PgError
		if !errors.As(err, &problem) || problem.ConstraintName != name {
			t.Fatalf("expected guard %s, got %v", name, err)
		}
	}

	// Minimal catalog from immediately before the compatibility migrations.
	exec(`
		CREATE TABLE deployment_rollback_operations (
			id uuid PRIMARY KEY, status text, receipt jsonb, production_verify_after timestamptz
		);
		CREATE TABLE gateway_traffic_runtime_observations (boot_id uuid);
		CREATE TABLE compute_nodes (name text, role text, lifecycle text, gateway_target_url text,
			active boolean GENERATED ALWAYS AS (lifecycle IN ('active', 'recovering')) STORED);
		CREATE TABLE orgs (id uuid, deleted_pending boolean, personal_org boolean, resource_ownership_enabled boolean);
		CREATE TABLE accounts (id uuid, status text);
		CREATE TABLE managed_postgres_cutovers (
			id uuid PRIMARY KEY, app_id uuid, state text, verified_at timestamptz, retry_at timestamptz, updated_at timestamptz
		);
		CREATE TABLE apps (
			id uuid PRIMARY KEY, status text, org_id uuid, account_id uuid, managed_postgres_admission_cutover_id uuid,
			managed_postgres_admission_fenced_at timestamptz
		);
		CREATE TABLE deployments (
			id uuid PRIMARY KEY, app_id uuid, status text, deleted_at timestamptz,
			traffic_percent integer, promoted_at timestamptz, rollout_completed_at timestamptz
		);
		CREATE TABLE release_database_switches (
			id uuid PRIMARY KEY, app_id uuid, cutover_id uuid, phase text, fenced_at timestamptz,
			target_deployment_id uuid, undone_deployment_ids uuid[], activated_at timestamptz,
			release_switched_at timestamptz, lease_token text, lease_until timestamptz,
			failure_code text NOT NULL DEFAULT ''
		);
		CREATE TABLE release_database_switch_recoveries (switch_id uuid, activated_at timestamptz);
	`)
	apply("20261217093213020_release_database_switch_health.sql")
	apply("20261217093213030_release_database_switch_verification.sql")
	apply("20261217093213160_guard_rollback_worker_compatibility.sql")
	apply("20261217093213170_preserve_rollback_upgrade_handoffs.sql")
	exec(`
		INSERT INTO deployment_rollback_operations (id,status,receipt,production_verify_after,rollback_health_after) VALUES
			('00000000-0000-0000-0000-000000000001','complete','{"verification":{}}',NULL,now()),
			('00000000-0000-0000-0000-000000000002','complete','{"verification_path":"/"}',now(),NULL);
		INSERT INTO orgs VALUES('00000000-0000-0000-0000-000000000003',false,false,true);
		INSERT INTO accounts VALUES('00000000-0000-0000-0000-000000000004','active');
		INSERT INTO apps (id,status,org_id,account_id,managed_postgres_admission_cutover_id,managed_postgres_admission_fenced_at) VALUES
			('00000000-0000-0000-0000-000000000010','active','00000000-0000-0000-0000-000000000003',
			 '00000000-0000-0000-0000-000000000004','00000000-0000-0000-0000-000000000020',now()-interval '10 seconds'),
			('00000000-0000-0000-0000-000000000011','deleted','00000000-0000-0000-0000-000000000003',
			 '00000000-0000-0000-0000-000000000004','00000000-0000-0000-0000-000000000021',NULL);
		INSERT INTO managed_postgres_cutovers (id,app_id,state)
			SELECT managed_postgres_admission_cutover_id,id,'verified' FROM apps;
		INSERT INTO deployments
			SELECT '00000000-0000-0000-0000-000000000030',id,'live',NULL,100,now(),now() FROM apps WHERE status='active';
		INSERT INTO release_database_switches
			SELECT managed_postgres_admission_cutover_id,id,managed_postgres_admission_cutover_id,'switching',
				managed_postgres_admission_fenced_at,'00000000-0000-0000-0000-000000000030',
				ARRAY['00000000-0000-0000-0000-000000000040'::uuid],NULL,NULL,'old',now()+interval '1 hour'
			FROM apps WHERE status='active';
		-- An old worker published under the admission fence and saved its progress.
		UPDATE release_database_switches SET release_switched_at=now();
	`)
	const isolation = "20261217093213180_isolate_rollback_upgrade_work.sql"
	up := migrationSQL(isolation)
	expectGuard(up, "legacy_database_switch_release_pending")
	exec("UPDATE release_database_switches SET release_switched_at=NULL")
	// The traffic write can also commit before the old worker saves progress.
	expectGuard(up, "legacy_database_switch_release_pending")
	// A failed migration releases its locks and leaves the legacy activation
	// path available. The same migration can proceed once this switch commits.
	exec(`UPDATE managed_postgres_cutovers SET state='activated'
		WHERE id IN (SELECT cutover_id FROM release_database_switches)`)
	apply(isolation)
	exec(`UPDATE managed_postgres_cutovers SET state='verified'
		WHERE id IN (SELECT cutover_id FROM release_database_switches)`)

	exec(`INSERT INTO compute_nodes (name, role, lifecycle, gateway_target_url)
		VALUES ('inactive-gateway','compute-only','inactive','tcp://127.0.0.1:8080')`)
	roster, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = roster.Rollback(ctx) }()
	if _, err := roster.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('gregale.progressive-gateway-roster.v1:' || 'compute_nodes'::regclass::oid::text, 0))`); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `SET LOCAL lock_timeout='100ms';
		UPDATE compute_nodes SET lifecycle='active' WHERE name='inactive-gateway'`)
	var waitErr *pgconn.PgError
	if !errors.As(err, &waitErr) || waitErr.Code != "55P03" {
		t.Fatalf("gateway activation should wait for traffic commit, got %v", err)
	}
	if err := roster.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	exec("UPDATE compute_nodes SET lifecycle='active' WHERE name='inactive-gateway'")

	var claimedLegacy bool
	err = pool.QueryRow(ctx, `
		WITH due AS (
			SELECT id FROM deployment_rollback_operations WHERE status='complete' AND production_verify_after<=now()
			ORDER BY production_verify_after,id LIMIT 10 FOR UPDATE SKIP LOCKED
		), claimed AS (
			UPDATE deployment_rollback_operations r SET production_verify_after=now()+interval '45 seconds'
			FROM due WHERE r.id=due.id RETURNING receipt
		)
		SELECT count(*)=1 AND bool_and(receipt ? 'verification_path') FROM claimed`).Scan(&claimedLegacy)
	if err != nil || !claimedLegacy {
		t.Fatalf("legacy queue should claim only the legacy job: %t %v", claimedLegacy, err)
	}
	var isolated bool
	err = pool.QueryRow(ctx, `SELECT production_verify_after IS NULL AND rollback_health_after<=now()
		FROM deployment_rollback_operations WHERE receipt ? 'verification'`).Scan(&isolated)
	if err != nil || !isolated {
		t.Fatalf("modern health work was not isolated: %t %v", isolated, err)
	}

	if tag := exec("UPDATE release_database_switches SET lease_token='another-old-worker'"); tag.RowsAffected() != 0 {
		t.Fatal("old worker claimed a release-changing switch at publication")
	}
	exec("UPDATE release_database_switches SET release_switched_at=now()")
	var owns bool
	err = pool.QueryRow(ctx, "SELECT database_switch_owns_release(id) FROM release_database_switches").Scan(&owns)
	if err != nil || owns {
		t.Fatalf("an unrelated publication was attributed to the switch: %t %v", owns, err)
	}
	expectGuard("UPDATE managed_postgres_cutovers SET state='activated'", "guard_database_switch_release_activation")
	expectGuard("UPDATE managed_postgres_cutovers SET state='cancelling'", "guard_database_switch_cancellation")

	// The shared sweep uses the live owner state. Its bulk UPDATE must
	// skip the fenced row and continue cancelling an unrelated cutover.
	exec("UPDATE orgs SET deleted_pending=true")
	queries, err := os.ReadFile("../pkg/state/queries.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, cleanup, _ := strings.Cut(string(queries), "-- name: CancelDeletedOwnerManagedPostgresCutovers :exec\n")
	cleanup, _, _ = strings.Cut(cleanup, "-- name:")
	cleanup = strings.ReplaceAll(strings.ReplaceAll(cleanup, "sqlc.arg(now)::timestamptz", "clock_timestamp()"), "sqlc.arg(now)", "clock_timestamp()")
	if tag := exec(cleanup); tag.RowsAffected() != 1 {
		t.Fatalf("owner cleanup affected %d rows, want one", tag.RowsAffected())
	}
	var fenced, cancelled string
	err = pool.QueryRow(ctx, `SELECT min(state) FILTER (WHERE app_id='00000000-0000-0000-0000-000000000010'),
		min(state) FILTER (WHERE app_id='00000000-0000-0000-0000-000000000011') FROM managed_postgres_cutovers`).Scan(&fenced, &cancelled)
	if err != nil || fenced != "verified" || cancelled != "cancelling" {
		t.Fatalf("cleanup state: fenced=%s other=%s err=%v", fenced, cancelled, err)
	}
	exec("DELETE FROM managed_postgres_cutovers WHERE state='cancelling'")
	exec("UPDATE orgs SET deleted_pending=false")

	// Withdrawing the unowned target permits safe cancellation. While there
	// is still a fence, a stale worker cannot republish the target.
	exec("UPDATE deployments SET traffic_percent=0")
	expectGuard("UPDATE deployments SET traffic_percent=100", "guard_database_switch_release_publication")
	exec("UPDATE managed_postgres_cutovers SET state='cancelling'")
	exec("UPDATE managed_postgres_cutovers SET state='cancelled'")

	// A new worker writes the epoch with the traffic mutation. Losing the
	// later checkpoint leaves the publication attributable and activatable.
	exec("UPDATE managed_postgres_cutovers SET state='verified'")
	exec(`
		SELECT set_config('faas.database_switch_recovery_worker','on',true);
		UPDATE release_database_switches SET lease_token='current',release_switched_at=NULL;
		SELECT set_config('faas.database_switch_publisher','current',true);
		UPDATE deployments SET traffic_percent=100,promoted_at=clock_timestamp();
		UPDATE release_database_switches sw SET release_promotion_epoch=greatest(d.promoted_at,d.rollout_completed_at)
		FROM deployments d WHERE d.id=sw.target_deployment_id;
	`)
	exec("UPDATE managed_postgres_cutovers SET state='activated'")

	// A new worker can start verification for an old, unreserved switch.
	exec(`UPDATE release_database_switches SET phase='resuming', activated_at=now(), health_status='checking',
		lease_token=NULL, lease_until=NULL`)
	oldClaim := "UPDATE release_database_switches SET lease_token='old-worker', lease_until=now()+interval '2 minutes'"
	if tag := exec(oldClaim); tag.RowsAffected() != 0 {
		t.Fatal("old worker leased an in-progress health check")
	}
	if tag := exec(`
		SELECT set_config('faas.database_switch_recovery_worker','on',true);
		UPDATE release_database_switches SET lease_token='verification-worker', lease_until=now()+interval '2 minutes'
	`); tag.RowsAffected() != 1 {
		t.Fatal("new worker could not lease the health check")
	}
	exec("UPDATE release_database_switches SET health_status='', lease_token=NULL, lease_until=NULL")
	if tag := exec(oldClaim); tag.RowsAffected() != 1 {
		t.Fatal("old worker could not lease ordinary resume work")
	}
}
