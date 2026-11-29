-- filename: 20261129073924200_sandbox_browser_profiles_idx.sql
-- migration-compat: expand
-- ADR-20261128180713 §2: the sessions holding a browser profile, which a
-- profile's delete and writer checks read. Built concurrently so
-- sandbox_sessions writes never wait; no timeout bound.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'sandbox_sessions_browser_profile_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX sandbox_sessions_browser_profile_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS sandbox_sessions_browser_profile_idx
    ON sandbox_sessions (browser_profile_id) WHERE browser_profile_id IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_browser_profile_idx;
