-- filename: 20261210200000500_runtime_snapshot_node_scope_validate.sql
-- migration-compat: expand
--
-- ADR-171 amendment 2: validate the node scope check added NOT VALID by the
-- previous migration. Every existing row has the default ''.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE runtime_snapshots VALIDATE CONSTRAINT runtime_snapshots_node_id_check;

-- +goose Down
SELECT 1;
