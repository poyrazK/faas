-- filename: 20261205214118400_managed_valkey_cache_history.sql
-- migration-compat: expand
-- Every app that has ever been a managed cache, kept after the cache is
-- deleted and its app purged, so `gregale billing costs` still marks that
-- cache's usage in the period "(Redis cache)" (prod hunt 2026-12-05). The
-- managed_valkey_caches marker goes with the app row on purge; this table
-- has no foreign key to apps. Rows are removed with the account.
-- Older apids do not write it; the backfill covers every cache made before
-- this migration, and apid writes a row with each new marker.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS managed_valkey_cache_history (
    app_id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS managed_valkey_cache_history_account_idx ON managed_valkey_cache_history (account_id);
INSERT INTO managed_valkey_cache_history (app_id, account_id, created_at)
SELECT app_id, account_id, created_at FROM managed_valkey_caches
ON CONFLICT (app_id) DO NOTHING;

-- +goose Down
DROP TABLE IF EXISTS managed_valkey_cache_history;
