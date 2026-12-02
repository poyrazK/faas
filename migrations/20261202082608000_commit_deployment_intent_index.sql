-- adr: 20261112140000
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
DROP INDEX CONCURRENTLY IF EXISTS deployments_commit_changes_unreconciled;
CREATE INDEX CONCURRENTLY deployments_commit_changes_unreconciled ON deployments(revision, id)
 WHERE status='live' AND commit_changes_intent IS NOT NULL AND commit_changes_reconciled_at IS NULL;

RESET statement_timeout;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS deployments_commit_changes_unreconciled;
