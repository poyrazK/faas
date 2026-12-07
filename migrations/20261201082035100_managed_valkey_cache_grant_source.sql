-- filename: 20261201082035100_managed_valkey_cache_grant_source.sql
-- migration-compat: expand
-- A cache binding records the variable it set and what made it
-- (ADR-20261116192126 amendment 3): `gregale redis bind` (cli), Compose cache
-- provisioning (compose) or a deploy of gregale.yaml `caches:` (manifest).
-- A deploy removes only the manifest bindings its gregale.yaml no longer
-- declares, so a binding made by hand is never dropped by a deploy. Older
-- apids insert without the columns and get the defaults: a hand binding.
-- Every step commits on its own and is guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE managed_valkey_cache_grants ADD COLUMN IF NOT EXISTS env_key text NOT NULL DEFAULT '';
ALTER TABLE managed_valkey_cache_grants ADD COLUMN IF NOT EXISTS source text NOT NULL DEFAULT 'cli';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_valkey_cache_grants'::regclass AND conname = 'managed_valkey_cache_grants_source_chk') THEN
  ALTER TABLE managed_valkey_cache_grants ADD CONSTRAINT managed_valkey_cache_grants_source_chk CHECK (source IN ('cli', 'compose', 'manifest')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE managed_valkey_cache_grants VALIDATE CONSTRAINT managed_valkey_cache_grants_source_chk;
SET statement_timeout = 0;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'managed_valkey_cache_grants_account_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX managed_valkey_cache_grants_account_idx';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS managed_valkey_cache_grants_account_idx ON managed_valkey_cache_grants (account_id);

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS managed_valkey_cache_grants_account_idx;
ALTER TABLE managed_valkey_cache_grants DROP CONSTRAINT IF EXISTS managed_valkey_cache_grants_source_chk;
ALTER TABLE managed_valkey_cache_grants DROP COLUMN IF EXISTS source;
ALTER TABLE managed_valkey_cache_grants DROP COLUMN IF EXISTS env_key;
