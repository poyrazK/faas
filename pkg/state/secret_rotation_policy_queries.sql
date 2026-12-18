-- ADR-20261205144951 §2: rotate-every policies for sealed keys.

-- name: UpsertSecretRotationPolicy :one
INSERT INTO secret_rotation_policies (account_id, target_kind, target_id, scope, key, every_days, created_by)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(target_kind)::text, sqlc.narg(target_id)::uuid,
    sqlc.arg(scope)::text, sqlc.arg(key)::text, sqlc.arg(every_days)::integer, sqlc.narg(created_by)::uuid)
ON CONFLICT (account_id, target_kind, coalesce(target_id, '00000000-0000-0000-0000-000000000000'::uuid), scope, key)
DO UPDATE SET every_days = excluded.every_days, updated_at = now()
RETURNING account_id, target_kind, target_id, scope, key, every_days, created_at, updated_at;

-- name: CountSecretRotationPolicies :one
SELECT count(*)::integer FROM secret_rotation_policies WHERE account_id = sqlc.arg(account_id)::uuid;

-- name: SecretRotationPolicyExists :one
SELECT EXISTS (
    SELECT 1 FROM secret_rotation_policies
    WHERE account_id = sqlc.arg(account_id)::uuid AND target_kind = sqlc.arg(target_kind)::text
      AND coalesce(target_id, '00000000-0000-0000-0000-000000000000'::uuid) = coalesce(sqlc.narg(target_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
      AND scope = sqlc.arg(scope)::text AND key = sqlc.arg(key)::text
)::boolean;

-- name: DeleteSecretRotationPolicy :execrows
DELETE FROM secret_rotation_policies
WHERE account_id = sqlc.arg(account_id)::uuid AND target_kind = sqlc.arg(target_kind)::text
  AND coalesce(target_id, '00000000-0000-0000-0000-000000000000'::uuid) = coalesce(sqlc.narg(target_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
  AND scope = sqlc.arg(scope)::text AND key = sqlc.arg(key)::text;

-- name: ListSecretRotationPolicies :many
SELECT account_id, target_kind, target_id, scope, key, every_days, created_at, updated_at
FROM secret_rotation_policies
WHERE account_id = sqlc.arg(account_id)::uuid
ORDER BY target_kind, target_id NULLS FIRST, scope, key;

-- name: ListSecretRotationPolicyOwners :many
-- The weekly digest's owners (ADR-20261205144951 §5), paged by account ID.
SELECT DISTINCT account_id FROM secret_rotation_policies
WHERE account_id > sqlc.arg(after)::uuid
ORDER BY account_id
LIMIT sqlc.arg(lim)::int;

-- name: LockSecretRotationPolicies :exec
-- Serializes one owner's policy writes so the count limit holds.
SELECT pg_advisory_xact_lock(hashtextextended('secret_rotation_policies:' || sqlc.arg(account_id)::uuid::text, 0));

-- name: ClaimSecretRotationDigestNotice :execrows
-- Claims one weekly digest for a direct send (ADR-20261205144951 amendment
-- 2026-12-10); zero rows when this owner, recipient and week was mailed.
INSERT INTO secret_rotation_digest_notices (owner_account_id, recipient_account_id, week_start, mailed_at)
VALUES (sqlc.arg(owner_account_id)::uuid, sqlc.arg(recipient_account_id)::uuid, sqlc.arg(week_start)::date, sqlc.arg(mailed_at)::timestamptz)
ON CONFLICT DO NOTHING;

-- name: ReleaseSecretRotationDigestNotice :execrows
-- Gives a claim back after its send failed, so the next pass retries it.
DELETE FROM secret_rotation_digest_notices
WHERE owner_account_id = sqlc.arg(owner_account_id)::uuid AND recipient_account_id = sqlc.arg(recipient_account_id)::uuid
  AND week_start = sqlc.arg(week_start)::date AND mailed_at = sqlc.arg(mailed_at)::timestamptz;
