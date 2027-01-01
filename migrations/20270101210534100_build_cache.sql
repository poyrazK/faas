-- filename: 20270101210534100_build_cache.sql
-- migration-compat: expand
-- ADR-20270101141700: the index of the shared build cache. The files are in
-- platform storage at build-cache/<account_id>/<id>. No table references
-- accounts: a deleted account's rows must outlive it until the sweep has
-- deleted its files.

-- +goose Up
CREATE TABLE IF NOT EXISTS build_cache_entries (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL,
 tool text NOT NULL CHECK (tool IN ('turborepo','sccache','go','gradle','bazel','nx','ccache')),
 cache_key text NOT NULL CHECK (char_length(cache_key) BETWEEN 1 AND 128),
 state text NOT NULL CHECK (state IN ('uploading','live','deleted')),
 size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
 task_duration_ms bigint NOT NULL DEFAULT 0 CHECK (task_duration_ms >= 0),
 tag text NOT NULL DEFAULT '' CHECK (char_length(tag) <= 600),
 created_at timestamptz NOT NULL DEFAULT now(),
 last_used_at timestamptz NOT NULL DEFAULT now(),
 deleted_at timestamptz,
 CHECK ((state = 'deleted') = (deleted_at IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS build_cache_entries_live_idx ON build_cache_entries (account_id, tool, cache_key) WHERE state = 'live';
CREATE INDEX IF NOT EXISTS build_cache_entries_lru_idx ON build_cache_entries (account_id, last_used_at, id) WHERE state = 'live';
CREATE INDEX IF NOT EXISTS build_cache_entries_deleted_idx ON build_cache_entries (deleted_at) WHERE state = 'deleted';
CREATE INDEX IF NOT EXISTS build_cache_entries_uploading_idx ON build_cache_entries (created_at) WHERE state = 'uploading';

-- One row per account with a cache: its live totals. Its lock orders every
-- change to the account's live entries.
CREATE TABLE IF NOT EXISTS build_cache_accounts (
 account_id uuid PRIMARY KEY,
 live_bytes bigint NOT NULL DEFAULT 0 CHECK (live_bytes >= 0),
 live_entries bigint NOT NULL DEFAULT 0 CHECK (live_entries >= 0)
);

CREATE TABLE IF NOT EXISTS build_cache_daily (
 account_id uuid NOT NULL,
 day date NOT NULL,
 hits bigint NOT NULL DEFAULT 0,
 misses bigint NOT NULL DEFAULT 0,
 uploads bigint NOT NULL DEFAULT 0,
 downloaded_bytes bigint NOT NULL DEFAULT 0,
 uploaded_bytes bigint NOT NULL DEFAULT 0,
 saved_ms bigint NOT NULL DEFAULT 0,
 PRIMARY KEY (account_id, day)
);

-- +goose Down
DROP TABLE IF EXISTS build_cache_daily;
DROP TABLE IF EXISTS build_cache_accounts;
DROP TABLE IF EXISTS build_cache_entries;
