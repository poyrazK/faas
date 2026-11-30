-- filename: 20261130200900100_managed_valkey_cache_samples.sql
-- migration-compat: expand
-- Usage samples of managed Redis caches (ADR-20261116192126 amendment 2).
-- gatewayd-internal asks a cache for INFO on a client session at most once a
-- minute and writes one row. evicted_delta is the evictions since the last
-- sample of the same Valkey run; reset marks the first sample of a new run on
-- a deployment that already had another run: Valkey restarted empty without a
-- resize or update (a guest OOM kill, a cold boot after a lost snapshot).
-- Rows older than 7 days are deleted by the writer.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS managed_valkey_cache_samples (
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    sampled_at timestamptz NOT NULL,
    deployment_id text NOT NULL DEFAULT '',
    instance_id text NOT NULL DEFAULT '',
    run_id text NOT NULL CHECK (run_id ~ '^[0-9a-f]{40}$'),
    used_memory_bytes bigint NOT NULL CHECK (used_memory_bytes >= 0),
    rss_bytes bigint NOT NULL CHECK (rss_bytes >= 0),
    maxmemory_bytes bigint NOT NULL CHECK (maxmemory_bytes >= 0),
    keys bigint NOT NULL CHECK (keys >= 0),
    evicted_keys bigint NOT NULL CHECK (evicted_keys >= 0),
    expired_keys bigint NOT NULL CHECK (expired_keys >= 0),
    keyspace_hits bigint NOT NULL CHECK (keyspace_hits >= 0),
    keyspace_misses bigint NOT NULL CHECK (keyspace_misses >= 0),
    connected_clients integer NOT NULL CHECK (connected_clients >= 0),
    uptime_seconds bigint NOT NULL CHECK (uptime_seconds >= 0),
    evicted_delta bigint NOT NULL DEFAULT 0 CHECK (evicted_delta >= 0),
    reset boolean NOT NULL DEFAULT false,
    PRIMARY KEY (app_id, sampled_at)
);
CREATE INDEX IF NOT EXISTS managed_valkey_cache_samples_run_idx
    ON managed_valkey_cache_samples (app_id, run_id, sampled_at DESC);
CREATE INDEX IF NOT EXISTS managed_valkey_cache_samples_sampled_idx
    ON managed_valkey_cache_samples (sampled_at);

-- +goose Down
DROP TABLE IF EXISTS managed_valkey_cache_samples;
