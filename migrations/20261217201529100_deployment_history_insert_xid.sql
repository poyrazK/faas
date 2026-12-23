-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- A row's xmin changes on status updates. Keep the original top-level
-- transaction ID instead, including for inserts made inside a savepoint.
-- Separate ADD and SET DEFAULT to avoid a table rewrite. Existing rows
-- predate every snapshot issued by this version and remain NULL.
ALTER TABLE deployments ADD COLUMN IF NOT EXISTS history_insert_xid xid8;
ALTER TABLE deployments ALTER COLUMN history_insert_xid SET DEFAULT pg_current_xact_id();

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployments DROP COLUMN IF EXISTS history_insert_xid;
