-- filename: 20261209111201100_analytics_cold_tier.sql
-- ADR 20261208165344: analytics cold tier. Raw events older than the hot
-- window move to the archive bucket one (environment, UTC day) at a time.
-- analytics_archive_days claims and then records each archived day's
-- object (raw rows are deleted only once it is done); environment_id
-- has no foreign key so the row outlives a deleted environment until its
-- object is deleted. analytics_daily keeps per-event day summaries so event
-- charts span the plan's whole retention.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS analytics_archive_days (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    environment_id uuid NOT NULL,
    day date NOT NULL,
    -- the day's key prefix; its parts are part-NNNNN.ndjson.gz.age under it.
    object_key text NOT NULL,
    parts integer NOT NULL DEFAULT 0,
    events bigint NOT NULL,
    bytes bigint NOT NULL,
    archived_at timestamptz NOT NULL DEFAULT now(),
    -- claimed while one apid seals and uploads the day; done once the
    -- object and summaries exist and raw rows may be deleted.
    state text NOT NULL DEFAULT 'claimed',
    claim_id uuid NOT NULL,
    claimed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (environment_id, day),
    CONSTRAINT analytics_archive_days_chk CHECK (
        state IN ('claimed', 'done')
        AND parts >= 0 AND events >= 0 AND bytes >= 0 AND object_key LIKE 'faas-analytics/%')
);
CREATE INDEX IF NOT EXISTS analytics_archive_days_day_idx ON analytics_archive_days (day);
CREATE INDEX IF NOT EXISTS analytics_archive_days_account_idx ON analytics_archive_days (account_id);

CREATE TABLE IF NOT EXISTS analytics_daily (
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    day date NOT NULL,
    events bigint NOT NULL,
    customers bigint NOT NULL,
    subjects bigint NOT NULL,
    value_sum bigint NOT NULL,
    -- events and value of events that carry a subject, for unit=subject.
    subject_events bigint NOT NULL,
    subject_value_sum bigint NOT NULL,
    PRIMARY KEY (environment_id, name, day),
    CONSTRAINT analytics_daily_chk CHECK (
        name ~ '^[a-z][a-z0-9_.-]{0,63}$'
        AND events >= 0 AND customers >= 0 AND subjects >= 0)
);
CREATE INDEX IF NOT EXISTS analytics_daily_day_idx ON analytics_daily (day);

-- +goose Down
DROP TABLE IF EXISTS analytics_daily;
DROP TABLE IF EXISTS analytics_archive_days;
