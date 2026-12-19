-- filename: 20261219195938120_sandbox_pipeline_daily_usage.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_pipeline_plans ADD COLUMN IF NOT EXISTS last_admitted_on date;
ALTER TABLE sandbox_pipeline_attempts ADD COLUMN IF NOT EXISTS admitted_on date,
    ADD COLUMN IF NOT EXISTS reserved_mb_ms bigint;

-- Totals survive individual run deletion. Only the admission UTC day is
-- live. Grouping by workflow keeps application reads independent of run count.
CREATE TABLE IF NOT EXISTS sandbox_pipeline_daily_usage (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    usage_day date NOT NULL,
    workflow_name text NOT NULL,
    runs bigint NOT NULL CHECK (runs >= 0),
    reserved_mb_ms bigint NOT NULL CHECK (reserved_mb_ms >= 0),
    used_mb_ms bigint NOT NULL DEFAULT 0 CHECK (used_mb_ms >= 0),
    PRIMARY KEY (account_id, app_id, usage_day, workflow_name)
);
CREATE INDEX IF NOT EXISTS sandbox_pipeline_daily_usage_day_idx ON sandbox_pipeline_daily_usage (usage_day);

CREATE TABLE IF NOT EXISTS sandbox_pipeline_app_policies (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    policy jsonb NOT NULL,
    PRIMARY KEY (account_id, app_id)
);

-- +goose Down
DROP TABLE IF EXISTS sandbox_pipeline_app_policies;
DROP TABLE IF EXISTS sandbox_pipeline_daily_usage;
ALTER TABLE sandbox_pipeline_attempts DROP COLUMN IF EXISTS reserved_mb_ms, DROP COLUMN IF EXISTS admitted_on;
ALTER TABLE sandbox_pipeline_plans DROP COLUMN IF EXISTS last_admitted_on;
