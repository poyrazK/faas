-- name: LockReleaseNoteAccount :one
SELECT id FROM accounts WHERE id = sqlc.arg(account_id) FOR NO KEY UPDATE;

-- name: LatestReleaseNoteSummary :one
-- With prefer_ready, a finished summary comes before a newer one that is
-- still being written or that failed.
SELECT * FROM release_note_summaries
WHERE deployment_id = sqlc.arg(deployment_id) AND baseline_id = sqlc.arg(baseline_id)
ORDER BY (sqlc.arg(prefer_ready)::boolean AND status = 'ready') DESC, created_at DESC, id DESC
LIMIT 1;

-- name: CountReleaseNoteSummariesSince :one
-- A summary no worker started cost nothing and does not count.
SELECT count(*) FROM release_note_summaries
WHERE account_id = sqlc.arg(account_id) AND created_at >= sqlc.arg(since)::timestamptz
  AND error_code <> 'release_notes_summary_not_started';

-- name: InsertReleaseNoteSummary :one
INSERT INTO release_note_summaries (account_id, deployment_id, baseline_id, integration_id, model, facts)
VALUES (sqlc.arg(account_id), sqlc.arg(deployment_id), sqlc.arg(baseline_id), sqlc.arg(integration_id), sqlc.arg(model), sqlc.arg(facts))
RETURNING *;

-- name: ReleaseNoteIntegrationUsable :one
-- The rule outboundd applies before it calls a model for an account.
SELECT EXISTS (
    SELECT 1 FROM outbound_integrations
    WHERE id = sqlc.arg(id) AND account_id = sqlc.arg(account_id) AND enabled
      AND owner_kind = 'customer' AND provider_auth_mode = 'managed' AND ai_provider <> ''
);
