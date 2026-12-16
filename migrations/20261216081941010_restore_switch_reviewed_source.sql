-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_database_switches ADD COLUMN IF NOT EXISTS reviewed_source_hash text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE release_database_switches DROP COLUMN reviewed_source_hash;
