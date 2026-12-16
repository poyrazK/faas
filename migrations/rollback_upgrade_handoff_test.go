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
	apply := func(name string) {
		t.Helper()
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		exec(up)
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
		CREATE TABLE managed_postgres_cutovers (id uuid PRIMARY KEY, app_id uuid, state text);
		CREATE TABLE apps (
			id uuid PRIMARY KEY, status text, managed_postgres_admission_cutover_id uuid,
			managed_postgres_admission_fenced_at timestamptz
		);
		CREATE TABLE deployments (
			id uuid PRIMARY KEY, app_id uuid, status text, deleted_at timestamptz,
			traffic_percent integer, promoted_at timestamptz, rollout_completed_at timestamptz
		);
		CREATE TABLE release_database_switches (
			id uuid PRIMARY KEY, app_id uuid, cutover_id uuid, phase text, fenced_at timestamptz,
			target_deployment_id uuid, undone_deployment_ids uuid[], activated_at timestamptz,
			release_switched_at timestamptz, lease_token text, lease_until timestamptz
		);
		CREATE TABLE release_database_switch_recoveries (switch_id uuid, activated_at timestamptz);
	`)
	apply("20261216163441140_guard_rollback_worker_compatibility.sql")
	apply("20261216163441150_preserve_rollback_upgrade_handoffs.sql")
	exec(`
		INSERT INTO deployment_rollback_operations VALUES
			('00000000-0000-0000-0000-000000000001','complete','{"verification":{}}',now()),
			('00000000-0000-0000-0000-000000000002','complete','{"verification_path":"/"}',now());
		INSERT INTO apps VALUES
			('00000000-0000-0000-0000-000000000010','active','00000000-0000-0000-0000-000000000020',
			 now()-interval '10 seconds');
		INSERT INTO managed_postgres_cutovers
			SELECT managed_postgres_admission_cutover_id,id,'verified' FROM apps;
		INSERT INTO deployments
			SELECT '00000000-0000-0000-0000-000000000030',id,'live',NULL,100,now(),now() FROM apps;
		INSERT INTO release_database_switches
			SELECT managed_postgres_admission_cutover_id,id,managed_postgres_admission_cutover_id,'switching',
				managed_postgres_admission_fenced_at,'00000000-0000-0000-0000-000000000030',
				ARRAY['00000000-0000-0000-0000-000000000040'::uuid],NULL,NULL,'old',now()+interval '1 hour'
			FROM apps;
		-- An older worker observed the independently published target and saved a checkpoint.
		UPDATE release_database_switches SET release_switched_at=now();
	`)
	apply("20261216190816582_isolate_rollback_upgrade_work.sql")

	var claimedLegacy bool
	err := pool.QueryRow(ctx, `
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
}
