-- filename: 20261208091728100_analytics_event_sources_and_export.sql
-- ADR 20261205221000: analytics event sources and export.
-- analytics_events.source records where an event came from. Its CHECK is
-- added NOT VALID, so this locks analytics_events briefly without scanning
-- it; 20261208091728150 validates it and 20261208091728200 adds the ingest
-- key, settings and export destination tables.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS source text NOT NULL DEFAULT 'app';
-- +goose StatementBegin
DO $source$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'analytics_events'::regclass AND conname = 'analytics_events_source_chk') THEN
    ALTER TABLE analytics_events ADD CONSTRAINT analytics_events_source_chk
      CHECK (source IN ('app', 'server', 'browser', 'request')) NOT VALID;
  END IF;
END
$source$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_source_chk;
ALTER TABLE analytics_events DROP COLUMN IF EXISTS source;
