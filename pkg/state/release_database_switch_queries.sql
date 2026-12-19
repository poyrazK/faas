-- ADR-20261023181931: rollbacks that restore the database.

-- name: InsertReleaseDatabaseSwitch :one
-- No row when the account already runs max_active unfinished switches
-- (api.DatabaseSwitchesActivePerAccount).
INSERT INTO release_database_switches (
  id, account_id, app_id, scope, from_deployment_id, target_deployment_id, undone_deployment_ids,
  source_database_id, target_database_id, target_name, restore_point, migration_operation_id, phase, requested_by,
  phase_started_at, retry_at, created_at, updated_at, lease_token, lease_until, verification, reviewed_source_hash, rehearsal_run_id
)
SELECT
  sqlc.arg(id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(scope)::text,
  sqlc.narg(from_deployment_id)::uuid, sqlc.arg(target_deployment_id)::uuid, sqlc.arg(undone_deployment_ids)::uuid[],
  sqlc.arg(source_database_id)::uuid, sqlc.narg(target_database_id)::uuid, sqlc.arg(target_name)::text, sqlc.narg(restore_point)::timestamptz,
  sqlc.narg(migration_operation_id)::uuid,
  CASE WHEN sqlc.narg(migration_operation_id)::uuid IS NULL THEN 'restoring' ELSE 'staging' END, sqlc.arg(requested_by)::text,
  sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz, sqlc.arg(now)::timestamptz,
  CASE WHEN sqlc.narg(migration_operation_id)::uuid IS NOT NULL THEN 'migration-worker' END,
  CASE WHEN sqlc.narg(migration_operation_id)::uuid IS NOT NULL THEN 'infinity'::timestamptz END,
  sqlc.narg(verification)::jsonb, sqlc.arg(reviewed_source_hash)::text, sqlc.narg(rehearsal_run_id)::uuid
 WHERE (SELECT count(*) FROM release_database_switches active
         WHERE active.account_id = sqlc.arg(account_id)::uuid
           AND active.phase NOT IN ('completed', 'failed', 'cancelled')) < sqlc.arg(max_active)::integer
RETURNING *;

-- name: GetReleaseDatabaseSwitch :one
SELECT * FROM release_database_switches
 WHERE id = sqlc.arg(id)::uuid AND account_id = sqlc.arg(account_id)::uuid;

-- name: SaveRestoreSwitchVerificationReceipt :one
-- Each attempt updates the latest slot and, when passing, the last-pass slot
-- in one statement. A delayed older attempt can fill the pass slot without
-- replacing a newer outcome.
WITH owned_switch AS (
    SELECT id FROM release_database_switches
     WHERE id = sqlc.arg(switch_id)::uuid AND account_id = sqlc.arg(account_id)::uuid
       AND app_id = sqlc.arg(app_id)::uuid AND scope = sqlc.arg(scope)::text
     FOR KEY SHARE
), saved_receipt AS (
    INSERT INTO release_database_switch_verifications AS existing (switch_id, slot, attempted_at, attempt_id, receipt)
    SELECT owned_switch.id, slots.slot, sqlc.arg(attempted_at)::timestamptz, sqlc.arg(attempt_id)::uuid, sqlc.arg(receipt)::jsonb
      FROM owned_switch CROSS JOIN (VALUES ('latest_attempt'::text), ('last_pass'::text)) AS slots(slot)
     WHERE slots.slot = 'latest_attempt' OR sqlc.arg(passed)::boolean
     ORDER BY slots.slot
    ON CONFLICT (switch_id, slot) DO UPDATE
      SET attempted_at = excluded.attempted_at, attempt_id = excluded.attempt_id, receipt = excluded.receipt
    WHERE (existing.attempted_at, existing.attempt_id) < (excluded.attempted_at, excluded.attempt_id)
)
SELECT EXISTS (SELECT 1 FROM owned_switch);

-- name: ListReleaseDatabaseSwitchVerifications :many
SELECT COALESCE(v.slot, '')::text AS slot, v.receipt
  FROM release_database_switches sw
  LEFT JOIN release_database_switch_verifications v ON sw.id = v.switch_id
 WHERE sw.id = sqlc.arg(switch_id)::uuid AND sw.account_id = sqlc.arg(account_id)::uuid;

-- name: ListReleaseDatabaseSwitches :many
SELECT * FROM release_database_switches
 WHERE account_id = sqlc.arg(account_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
   AND (migration_operation_id IS NOT NULL) = sqlc.arg(migration)::boolean
 ORDER BY created_at DESC, id DESC
 LIMIT sqlc.arg(max_rows)::integer;

-- name: ClaimDueReleaseDatabaseSwitches :many
-- Leases due active switches. SKIP LOCKED keeps two apid workers from
-- waiting on each other's claim.
UPDATE release_database_switches sw
   SET lease_token = CASE WHEN sw.migration_operation_id IS NULL THEN sqlc.arg(token)::text ELSE sw.lease_token END,
       lease_until = CASE WHEN sw.migration_operation_id IS NULL THEN sqlc.arg(lease_until)::timestamptz ELSE sw.lease_until END,
       migration_lease_token = CASE WHEN sw.migration_operation_id IS NOT NULL THEN sqlc.arg(token)::text END,
       migration_lease_until = CASE WHEN sw.migration_operation_id IS NOT NULL THEN sqlc.arg(lease_until)::timestamptz END,
       updated_at = sqlc.arg(now)::timestamptz
  FROM (
    SELECT id FROM release_database_switches
     WHERE (phase NOT IN ('completed', 'failed', 'cancelled') OR
            (phase = 'completed' AND health_status = 'failed' AND verification #>> '{current,status}' = 'checking'))
       AND coalesce(sqlc.narg(verification_only)::boolean = (health_status = 'checking' OR phase = 'completed'), true)
       AND retry_at <= sqlc.arg(now)::timestamptz
       AND coalesce(CASE WHEN migration_operation_id IS NULL THEN lease_until ELSE migration_lease_until END
                    <= sqlc.arg(now)::timestamptz, true)
     ORDER BY retry_at, id
     LIMIT sqlc.arg(max_rows)::integer
     FOR UPDATE SKIP LOCKED
  ) due
 WHERE sw.id = due.id
RETURNING sw.*;

-- name: RenewReleaseDatabaseSwitchCheckLease :execrows
UPDATE release_database_switches
   SET lease_until = greatest(lease_until, sqlc.arg(lease_until)::timestamptz)
 WHERE id = sqlc.arg(id)::uuid
   AND migration_operation_id IS NULL
   AND ((phase = 'resuming' AND health_status = 'checking') OR
        (phase = 'completed' AND health_status = 'failed' AND verification #>> '{current,status}' = 'checking'))
   AND lease_token = sqlc.arg(token)::text AND lease_until > sqlc.arg(now)::timestamptz;

-- name: SaveReleaseDatabaseSwitch :one
-- A cancel the API accepted while the step ran holds the switch in its
-- cancellable phase: the drain's advance to switching is not saved and the
-- switch is due at once, so the next step aborts it.
UPDATE release_database_switches
   SET target_database_id = sqlc.narg(target_database_id)::uuid,
       cutover_id = sqlc.narg(cutover_id)::uuid,
       phase = CASE WHEN cancel_requested_at IS NOT NULL AND phase IN ('restoring', 'staging', 'verifying', 'fencing', 'settling', 'draining') AND sqlc.arg(phase)::text = 'switching'
                    THEN phase ELSE sqlc.arg(phase)::text END,
       failure_code = sqlc.arg(failure_code)::text,
       failure_detail = sqlc.arg(failure_detail)::text,
       last_error_code = sqlc.arg(last_error_code)::text,
       fenced_at = sqlc.narg(fenced_at)::timestamptz,
       drain_requested_at = sqlc.narg(drain_requested_at)::timestamptz,
       release_switched_at = sqlc.narg(release_switched_at)::timestamptz,
       activated_at = sqlc.narg(activated_at)::timestamptz,
       finished_at = sqlc.narg(finished_at)::timestamptz,
       phase_started_at = CASE WHEN cancel_requested_at IS NOT NULL AND phase IN ('restoring', 'staging', 'verifying', 'fencing', 'settling', 'draining') AND sqlc.arg(phase)::text = 'switching'
                               THEN phase_started_at ELSE sqlc.arg(phase_started_at)::timestamptz END,
       drain_retired = sqlc.arg(drain_retired)::integer,
       drain_parked = sqlc.arg(drain_parked)::integer,
       drain_pending = sqlc.arg(drain_pending)::integer,
       drain_blocked = sqlc.arg(drain_blocked)::integer,
       attempt_count = sqlc.arg(attempt_count)::integer,
       retry_at = CASE WHEN cancel_requested_at IS NOT NULL AND phase IN ('restoring', 'staging', 'verifying', 'fencing', 'settling', 'draining') AND sqlc.arg(phase)::text = 'switching'
                       THEN sqlc.arg(now)::timestamptz ELSE sqlc.arg(retry_at)::timestamptz END,
       lease_token = CASE WHEN migration_operation_id IS NOT NULL THEN lease_token END,
       lease_until = CASE WHEN migration_operation_id IS NOT NULL THEN lease_until END,
       migration_lease_token = NULL,
       migration_lease_until = NULL,
       health_status = sqlc.arg(health_status)::text,
       verification = sqlc.narg(verification)::jsonb,
       updated_at = sqlc.arg(now)::timestamptz
 WHERE id = sqlc.arg(id)::uuid
   AND phase NOT IN ('completed', 'failed', 'cancelled')
   AND (target_database_id IS NULL OR target_database_id = sqlc.narg(target_database_id)::uuid)
   AND CASE WHEN migration_operation_id IS NULL THEN lease_token ELSE migration_lease_token END = sqlc.arg(token)::text
   AND CASE WHEN migration_operation_id IS NULL THEN lease_until ELSE migration_lease_until END > sqlc.arg(now)::timestamptz
RETURNING *;

-- name: RequestReleaseDatabaseSwitchCancel :one
UPDATE release_database_switches
   SET cancel_requested_at = coalesce(cancel_requested_at, sqlc.arg(now)::timestamptz),
       retry_at = sqlc.arg(now)::timestamptz,
       updated_at = sqlc.arg(now)::timestamptz
 WHERE id = sqlc.arg(id)::uuid AND account_id = sqlc.arg(account_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
   AND phase IN ('restoring', 'staging', 'verifying', 'fencing', 'settling', 'draining')
RETURNING *;

-- name: QueueReleaseDatabaseSwitchVerification :one
UPDATE release_database_switches
   SET verification = sqlc.arg(verification)::jsonb, retry_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
 WHERE id = sqlc.arg(id)::uuid AND account_id = sqlc.arg(account_id)::uuid AND app_id = sqlc.arg(app_id)::uuid
   AND phase = 'completed' AND health_status = 'failed' AND activated_at IS NOT NULL
   AND migration_operation_id IS NULL AND lease_token IS NULL
   AND verification IS NOT DISTINCT FROM sqlc.narg(expected)::jsonb
RETURNING *;

-- name: SaveReleaseDatabaseSwitchVerification :one
UPDATE release_database_switches
   SET verification = sqlc.arg(verification)::jsonb, retry_at = sqlc.arg(retry_at)::timestamptz,
       lease_token = NULL, lease_until = NULL, updated_at = sqlc.arg(now)::timestamptz
 WHERE id = sqlc.arg(id)::uuid AND phase = 'completed' AND health_status = 'failed'
   AND verification #>> '{current,status}' = 'checking' AND verification #>> '{current,id}' = sqlc.arg(run_id)::text
   AND lease_token = sqlc.arg(token)::text AND lease_until > sqlc.arg(now)::timestamptz
RETURNING *;

-- name: GetReleaseDatabaseSwitchForApp :one
SELECT * FROM release_database_switches
 WHERE id = sqlc.arg(id)::uuid AND account_id = sqlc.arg(account_id)::uuid AND app_id = sqlc.arg(app_id)::uuid;

-- name: ListDrainingReleaseDatabaseSwitches :many
SELECT * FROM release_database_switches
 WHERE phase = 'draining' AND drain_requested_at IS NOT NULL AND cutover_id IS NOT NULL
 ORDER BY drain_requested_at, id
 LIMIT sqlc.arg(max_rows)::integer;

-- name: ListReleasesUndoneByDatabaseSwitches :many
SELECT DISTINCT undone::text AS deployment_id
  FROM release_database_switches sw, unnest(sw.undone_deployment_ids) AS undone
 WHERE sw.app_id = sqlc.arg(app_id)::uuid AND sw.scope = sqlc.arg(scope)::text AND sw.activated_at IS NOT NULL
 ORDER BY 1;
