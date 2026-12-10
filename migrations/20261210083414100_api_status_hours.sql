-- filename: 20261210083414100_api_status_hours.sql
-- ADR-20261209184217: an app's call status per UTC hour, for the seller's
-- status view and the opt-in public block on an MCP listing. apid folds
-- consumer usage events into it from memory (additive upserts), on every
-- plan, and deletes hours older than api.APIStatusRetentionDays.
-- latency_hist uses the request analytics buckets
-- (api.RequestAnalyticsLatencyBoundsMS) over calls the guest answered.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS api_status_hours (
    app_id          uuid        NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id      uuid        NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    hour_start      timestamptz NOT NULL,
    calls           bigint      NOT NULL DEFAULT 0,
    app_errors      bigint      NOT NULL DEFAULT 0,
    platform_errors bigint      NOT NULL DEFAULT 0,
    refusals        bigint      NOT NULL DEFAULT 0,
    latency_hist    bigint[]    NOT NULL,
    latency_max_ms  integer     NOT NULL DEFAULT 0,
    updated_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, hour_start),
    CONSTRAINT api_status_hours_hour_chk CHECK (
        isfinite(hour_start) AND hour_start = date_bin('1 hour', hour_start, TIMESTAMPTZ '2000-01-01 00:00:00+00')),
    CONSTRAINT api_status_hours_counts_chk CHECK (
        calls >= 0 AND app_errors >= 0 AND platform_errors >= 0 AND refusals >= 0
        AND app_errors + platform_errors + refusals <= calls),
    CONSTRAINT api_status_hours_hist_chk CHECK (
        cardinality(latency_hist) = 45 AND array_ndims(latency_hist) = 1 AND 0 <= ALL (latency_hist)),
    CONSTRAINT api_status_hours_latency_max_chk CHECK (latency_max_ms BETWEEN 0 AND 86400000)
);

CREATE INDEX IF NOT EXISTS api_status_hours_hour_idx ON api_status_hours (hour_start);

-- +goose Down
DROP TABLE IF EXISTS api_status_hours;
