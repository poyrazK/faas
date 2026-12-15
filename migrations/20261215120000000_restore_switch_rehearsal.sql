-- +goose Up
ALTER TABLE release_database_switches ADD COLUMN rehearsal_run_id uuid;

-- +goose Down
ALTER TABLE release_database_switches DROP COLUMN rehearsal_run_id;
