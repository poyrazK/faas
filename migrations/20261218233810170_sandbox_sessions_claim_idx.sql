-- filename: 20261218233810170_sandbox_sessions_claim_idx.sql
-- migration-compat: expand
-- ADR-20261027090013. ListClaimableSandboxSessions takes one head per
-- account. This index lets it step from account to account and read each
-- account's oldest claimable session, instead of sorting the whole queue on
-- every claim. It covers queued sessions and paused ones asked to resume.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'sandbox_sessions_claim_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX sandbox_sessions_claim_idx';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS sandbox_sessions_claim_idx
    ON sandbox_sessions (account_id, created_at, id)
    WHERE state = 'queued' OR (state = 'paused' AND resume_requested_at IS NOT NULL);
RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_claim_idx;
RESET lock_timeout;
