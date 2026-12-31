-- migration-compat: expand
-- ADR-20261231182920 §8: every row an earlier release wrote names an app or a
-- job task and no sandbox session, so it passes.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_storage_workload_credentials VALIDATE CONSTRAINT object_storage_workload_credentials_holder_check;

-- +goose Down
SELECT 1;
