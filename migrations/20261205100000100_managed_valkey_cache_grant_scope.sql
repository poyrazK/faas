-- filename: 20261205100000100_managed_valkey_cache_grant_scope.sql
-- migration-compat: expand
-- A cache binding names the environment it serves (ADR-20261116192126
-- amendment 5). The service TCP proxy admits a caller to a cache only from a
-- deployment in that environment, so a staging copy of a production app no
-- longer reaches the production cache (prod hunt 2026-12-05). Every existing
-- binding was made for production and gets the default scope. Older apids
-- insert without the column and get the default too.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE managed_valkey_cache_grants ADD COLUMN IF NOT EXISTS scope text NOT NULL DEFAULT 'default';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_valkey_cache_grants'::regclass AND conname = 'managed_valkey_cache_grants_scope_chk') THEN
  ALTER TABLE managed_valkey_cache_grants ADD CONSTRAINT managed_valkey_cache_grants_scope_chk
   CHECK (scope ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$') NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE managed_valkey_cache_grants VALIDATE CONSTRAINT managed_valkey_cache_grants_scope_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE managed_valkey_cache_grants DROP CONSTRAINT IF EXISTS managed_valkey_cache_grants_scope_chk;
ALTER TABLE managed_valkey_cache_grants DROP COLUMN IF EXISTS scope;
