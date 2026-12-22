-- filename: 20261222161456100_route_split_undo_requested.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261121170000 amendment 9: set while the undo of a done split waits for
-- the app's instances to be replaced at the size it gets back. The split stays
-- in phase done, so an apid without this column's code still reads it.
ALTER TABLE route_splits
    ADD COLUMN IF NOT EXISTS undo_requested_at timestamptz;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE route_splits DROP COLUMN IF EXISTS undo_requested_at;
-- +goose StatementEnd
