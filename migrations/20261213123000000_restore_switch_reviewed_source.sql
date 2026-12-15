-- +goose Up
ALTER TABLE release_database_switches ADD COLUMN reviewed_source_hash text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE release_database_switches DROP COLUMN reviewed_source_hash;
