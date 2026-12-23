-- filename: 20261216191258300_outbound_ai_usage_caller_sandbox_desktop_run.sql
-- ADR-20261215080439 §3: desktop runs call the account's AI integration
-- in process and settle under the caller 'sandbox_desktop_run', so
-- the usage caller CHECK accepts it.
--
-- The caller CHECK is replaced online through a widened copy, as in
-- 20261113123457477_outbound_ai_semantic_cache. Every step is guarded, so a
-- rerun after a partial failure converges.
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_usage_daily'::regclass
                AND conname = 'outbound_ai_usage_daily_caller_desktop_run_chk') THEN
  ALTER TABLE outbound_ai_usage_daily ADD CONSTRAINT outbound_ai_usage_daily_caller_desktop_run_chk
    CHECK (caller IN ('runs', 'replay', 'moderation', 'evaluation', 'semantic_cache', 'sandbox_extract', 'sandbox_desktop_run')
           OR caller ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$') NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE outbound_ai_usage_daily VALIDATE CONSTRAINT outbound_ai_usage_daily_caller_desktop_run_chk;
ALTER TABLE outbound_ai_usage_daily DROP CONSTRAINT IF EXISTS outbound_ai_usage_daily_caller_chk;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_usage_daily'::regclass
                AND conname = 'outbound_ai_usage_daily_caller_chk') THEN
  ALTER TABLE outbound_ai_usage_daily ADD CONSTRAINT outbound_ai_usage_daily_caller_chk
    CHECK (caller IN ('runs', 'replay', 'moderation', 'evaluation', 'semantic_cache', 'sandbox_extract', 'sandbox_desktop_run')
           OR caller ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$') NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE outbound_ai_usage_daily VALIDATE CONSTRAINT outbound_ai_usage_daily_caller_chk;
ALTER TABLE outbound_ai_usage_daily DROP CONSTRAINT IF EXISTS outbound_ai_usage_daily_caller_desktop_run_chk;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM outbound_ai_usage_daily WHERE caller = 'sandbox_desktop_run') THEN
  RAISE EXCEPTION 'delete sandbox_desktop_run usage rows before rollback';
 END IF;
 ALTER TABLE outbound_ai_usage_daily DROP CONSTRAINT IF EXISTS outbound_ai_usage_daily_caller_chk;
 ALTER TABLE outbound_ai_usage_daily ADD CONSTRAINT outbound_ai_usage_daily_caller_chk
   CHECK (caller IN ('runs', 'replay', 'moderation', 'evaluation', 'semantic_cache', 'sandbox_extract')
          OR caller ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$');
END $$;
-- +goose StatementEnd
RESET lock_timeout;
