-- filename: 20270102103331200_analytics_imports_events.sql
-- ADR-20270101182500: analytics_events may hold imported events, with or
-- without a customer. Each CHECK is replaced by a wider one under a new
-- name: added NOT VALID, validated under a lock that never blocks writes,
-- then the old one is dropped. No import event is written until the
-- analytics_import platform flag is on.
--
-- The index finds an import's events for its undo. It holds imported events
-- only, so it is empty here and costs live events nothing. Every step is
-- guarded, so a rerun after a partial failure converges.
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'analytics_events'::regclass AND conname = 'analytics_events_sources_chk') THEN
  ALTER TABLE analytics_events ADD CONSTRAINT analytics_events_sources_chk
    CHECK (source IN ('app', 'server', 'browser', 'request', 'import')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE analytics_events VALIDATE CONSTRAINT analytics_events_sources_chk;
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_source_chk;

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'analytics_events'::regclass AND conname = 'analytics_events_who_chk') THEN
  ALTER TABLE analytics_events ADD CONSTRAINT analytics_events_who_chk
    CHECK (customer_id IS NOT NULL OR (subject_hash IS NOT NULL AND source IN ('browser', 'import'))) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE analytics_events VALIDATE CONSTRAINT analytics_events_who_chk;
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_customer_chk;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'analytics_events_import_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX analytics_events_import_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS analytics_events_import_idx
    ON analytics_events (import_id) WHERE import_id IS NOT NULL;

RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
-- Imported events cannot be kept under the narrower CHECKs.
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS analytics_events_import_idx;
DELETE FROM analytics_events WHERE source = 'import';
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_source_chk;
ALTER TABLE analytics_events ADD CONSTRAINT analytics_events_source_chk
    CHECK (source IN ('app', 'server', 'browser', 'request'));
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_customer_chk;
ALTER TABLE analytics_events ADD CONSTRAINT analytics_events_customer_chk
    CHECK (customer_id IS NOT NULL OR (subject_hash IS NOT NULL AND source = 'browser'));
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_who_chk;
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_sources_chk;
RESET lock_timeout;
