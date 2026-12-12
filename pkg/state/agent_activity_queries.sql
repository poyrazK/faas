-- name: InsertAgentActivity :exec
-- ADR-20261107220000: one write request of an agent key.
-- run_token_id names the keyless CI run token the request came through
-- (ADR-20261211105719 amendment 2).
INSERT INTO agent_activity (id, key_id, account_id, org_id, method, path, status, approval_id, reason, run_token_id)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(key_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.narg(org_id)::uuid,
        sqlc.arg(method), sqlc.arg(path), sqlc.arg(status)::int, sqlc.narg(approval_id)::uuid, sqlc.narg(reason),
        sqlc.narg(run_token_id)::uuid);

-- name: ListAgentActivity :many
-- A key's rows since the retention cutoff, newest first, strictly before the
-- (created_at, id) cursor, with the keyless CI run each was made by
-- (ADR-20261211105719 amendment 2). A run_id other than 0 keeps only that
-- GitHub Actions run's rows, every attempt and token included.
SELECT a.id, a.key_id, a.account_id, a.org_id, a.method, a.path, a.status, a.approval_id, a.created_at, a.reason,
       t.agent_run
FROM agent_activity a
LEFT JOIN oidc_exchanged_tokens t ON t.id = a.run_token_id
WHERE a.key_id = sqlc.arg(key_id)::uuid
  AND a.created_at >= sqlc.arg(since)::timestamptz
  AND (a.created_at, a.id) < (sqlc.arg(before_at)::timestamptz, sqlc.arg(before_id)::uuid)
  AND (sqlc.arg(run_id)::bigint = 0 OR t.agent_run -> 'run_id' = to_jsonb(sqlc.arg(run_id)::bigint))
ORDER BY a.created_at DESC, a.id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: DeleteAgentActivityBefore :execrows
-- Rows older than the retention window, a bounded batch at a time.
DELETE FROM agent_activity
WHERE id IN (
    SELECT id FROM agent_activity
    WHERE created_at < sqlc.arg(cutoff)::timestamptz
    LIMIT sqlc.arg(batch)::int
);
