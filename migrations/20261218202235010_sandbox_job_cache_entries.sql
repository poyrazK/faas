-- filename: 20261218202235010_sandbox_job_cache_entries.sql
-- migration-compat: expand
-- A small per-account index over ordinary quota-bound workspace snapshots.
-- Older workers ignore it. Normal snapshot expiry removes the corresponding entry.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_job_cache_entries (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    cache_key text NOT NULL CHECK (cache_key ~ '^[0-9a-f]{64}$'),
    snapshot_id uuid NOT NULL UNIQUE REFERENCES sandbox_workspace_snapshots(id) ON DELETE CASCADE,
    last_used_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, cache_key)
);

-- +goose Down
DROP TABLE IF EXISTS sandbox_job_cache_entries;
