-- name: LockDocsFeedbackAccount :exec
-- Serializes one account's reports, so parallel ones cannot pass the daily
-- limit together. Held until the transaction ends.
SELECT pg_advisory_xact_lock(hashtextextended('docs_feedback:' || sqlc.arg(account_id)::uuid::text, 0));

-- name: CountDocsFeedback :one
SELECT count(*)::int FROM docs_feedback
WHERE account_id = sqlc.arg(account_id)::uuid AND created_at > sqlc.arg(since)::timestamptz;

-- name: InsertDocsFeedback :one
INSERT INTO docs_feedback (account_id, page, section, message, created_at)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(page)::text, sqlc.arg(section)::text,
        sqlc.arg(message)::text, sqlc.arg(created_at)::timestamptz)
RETURNING id;

-- name: ListDocsFeedback :many
SELECT id, account_id, page, section, message, created_at FROM docs_feedback
WHERE created_at >= sqlc.arg(since)::timestamptz
  AND (sqlc.arg(page)::text = '' OR page = sqlc.arg(page)::text)
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: DeleteDocsFeedbackBefore :execrows
DELETE FROM docs_feedback WHERE id IN (
  SELECT id FROM docs_feedback
  WHERE created_at < sqlc.arg(cutoff)::timestamptz
  ORDER BY created_at
  LIMIT sqlc.arg(batch)::int
);
