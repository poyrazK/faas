-- name: GetAgentPlanMandate :one
-- ADR-20261225143614 §2: the key's plan mandate, live or expired.
SELECT key_id, max_plan, expires_at, created_at, created_by
FROM agent_plan_mandates WHERE key_id = sqlc.arg(key_id)::uuid;

-- name: UpsertAgentPlanMandate :one
INSERT INTO agent_plan_mandates (key_id, max_plan, expires_at, created_at, created_by)
VALUES (sqlc.arg(key_id)::uuid, sqlc.arg(max_plan)::text, sqlc.arg(expires_at)::timestamptz, now(), sqlc.narg(created_by)::uuid)
ON CONFLICT (key_id) DO UPDATE
SET max_plan = EXCLUDED.max_plan,
    expires_at = EXCLUDED.expires_at,
    created_at = now(),
    created_by = EXCLUDED.created_by
RETURNING key_id, max_plan, expires_at, created_at, created_by;

-- name: DeleteAgentPlanMandate :exec
DELETE FROM agent_plan_mandates WHERE key_id = sqlc.arg(key_id)::uuid;

-- name: ClearAccountAgentPlanMandates :execrows
-- A person who lowers or cancels the plan ends every mandate of the account.
DELETE FROM agent_plan_mandates
WHERE key_id IN (SELECT id FROM api_keys WHERE account_id = sqlc.arg(account_id)::uuid);
