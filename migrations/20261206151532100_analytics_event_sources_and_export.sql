-- filename: 20261206151532100_analytics_event_sources_and_export.sql
-- ADR 20261205221000: analytics event sources and export.
-- analytics_events.source records where an event came from.
-- analytics_ingest_keys are environment keys for POST /v1/events (only the
-- SHA-256 of a key is stored). analytics_environment_settings turns request
-- events on and keeps the request telemetry fold cursor.
-- analytics_export_destinations are bucket and webhook exports; their secret
-- is sealed to the alerting seal domain.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS source text NOT NULL DEFAULT 'app';
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_source_chk;
ALTER TABLE analytics_events ADD CONSTRAINT analytics_events_source_chk
    CHECK (source IN ('app', 'server', 'browser', 'request')) NOT VALID;
ALTER TABLE analytics_events VALIDATE CONSTRAINT analytics_events_source_chk;

CREATE TABLE IF NOT EXISTS analytics_ingest_keys (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    kind text NOT NULL,
    name text NOT NULL,
    key_hash bytea NOT NULL,
    key_prefix text NOT NULL,
    allowed_origins text[] NOT NULL DEFAULT '{}',
    created_by text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at timestamptz,
    CONSTRAINT analytics_ingest_keys_chk CHECK (
        kind IN ('server', 'browser')
        AND length(key_hash) = 32
        AND name ~ '^[a-z][a-z0-9_.-]{0,63}$'
        AND cardinality(allowed_origins) <= 10
        AND (kind = 'browser') = (cardinality(allowed_origins) > 0))
);
CREATE UNIQUE INDEX IF NOT EXISTS analytics_ingest_keys_hash_idx ON analytics_ingest_keys (key_hash);
CREATE INDEX IF NOT EXISTS analytics_ingest_keys_env_idx ON analytics_ingest_keys (environment_id) WHERE revoked_at IS NULL;

CREATE TABLE IF NOT EXISTS analytics_environment_settings (
    environment_id uuid PRIMARY KEY REFERENCES project_environments(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    request_events boolean NOT NULL DEFAULT false,
    request_cursor_at timestamptz,
    request_cursor_id uuid,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS analytics_environment_settings_request_idx
    ON analytics_environment_settings (environment_id) WHERE request_events;

CREATE TABLE IF NOT EXISTS analytics_export_destinations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    kind text NOT NULL,
    name text NOT NULL,
    -- bucket: endpoint, region, bucket, prefix, access_key_id; webhook: url.
    config jsonb NOT NULL DEFAULT '{}'::jsonb,
    secret_sealed bytea NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    -- bucket: the last UTC day written; webhook: the last event sent.
    exported_through_day date,
    cursor_event_id bigint NOT NULL DEFAULT 0,
    lease_until timestamptz,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_success_at timestamptz,
    last_error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT analytics_export_destinations_chk CHECK (
        kind IN ('bucket', 'webhook')
        AND name ~ '^[a-z][a-z0-9_.-]{0,63}$'
        AND jsonb_typeof(config) = 'object'
        AND length(last_error) <= 1024),
    CONSTRAINT analytics_export_destinations_name_key UNIQUE (environment_id, name)
);
CREATE INDEX IF NOT EXISTS analytics_export_destinations_due_idx
    ON analytics_export_destinations (next_attempt_at) WHERE enabled;
-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS analytics_export_destinations;
DROP TABLE IF EXISTS analytics_environment_settings;
DROP TABLE IF EXISTS analytics_ingest_keys;
ALTER TABLE analytics_events DROP CONSTRAINT IF EXISTS analytics_events_source_chk;
ALTER TABLE analytics_events DROP COLUMN IF EXISTS source;
