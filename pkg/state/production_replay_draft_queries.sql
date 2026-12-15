-- name: GetProductionReplayDraft :one
SELECT repair_draft FROM api_sandbox_comparisons WHERE id = $1;

-- name: PrepareProductionReplayDraft :execrows
UPDATE api_sandbox_comparisons
SET repair_draft = sqlc.arg(repair_draft)::jsonb
WHERE id = sqlc.arg(id) AND (repair_draft IS NULL OR repair_draft = sqlc.arg(repair_draft)::jsonb);
