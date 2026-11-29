-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_migration_rehearsals
    ADD COLUMN IF NOT EXISTS tested_postgres_major smallint NOT NULL DEFAULT 0 CHECK (tested_postgres_major >= 0);

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_migration_rehearsals DROP COLUMN IF EXISTS tested_postgres_major;
