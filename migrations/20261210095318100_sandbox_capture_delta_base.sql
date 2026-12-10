-- filename: 20261210095318100_sandbox_capture_delta_base.sql
-- migration-compat: expand
-- ADR-20261122132055 memory delta amendment: a pause capture whose memory
-- went up as a delta names its base, the session's previous capture, and
-- its depth in the chain (1..SandboxCaptureDeltaChainMax). The sweep keeps a
-- consumed capture while a capture names it. A release that does not read
-- the columns never writes a delta (vmmd's sandbox_capture_deltas is off
-- until every node runs this one). Every step commits on its own and is
-- guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE sandbox_session_captures ADD COLUMN IF NOT EXISTS delta_base uuid;
ALTER TABLE sandbox_session_captures ADD COLUMN IF NOT EXISTS delta_depth smallint NOT NULL DEFAULT 0;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_session_captures'::regclass AND conname = 'sandbox_session_captures_delta_chk') THEN
  ALTER TABLE sandbox_session_captures ADD CONSTRAINT sandbox_session_captures_delta_chk
   CHECK (delta_depth BETWEEN 0 AND 8 AND (delta_base IS NULL) = (delta_depth = 0) AND delta_base IS DISTINCT FROM id) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE sandbox_session_captures VALIDATE CONSTRAINT sandbox_session_captures_delta_chk;
SET statement_timeout = 0;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'sandbox_session_captures_delta_base' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX sandbox_session_captures_delta_base';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS sandbox_session_captures_delta_base ON sandbox_session_captures (delta_base) WHERE delta_base IS NOT NULL;
RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_session_captures_delta_base;
ALTER TABLE sandbox_session_captures DROP CONSTRAINT IF EXISTS sandbox_session_captures_delta_chk;
ALTER TABLE sandbox_session_captures DROP COLUMN IF EXISTS delta_depth;
ALTER TABLE sandbox_session_captures DROP COLUMN IF EXISTS delta_base;
RESET lock_timeout;
