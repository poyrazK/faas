-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = 0;

ALTER TABLE deployment_rollback_operations
    VALIDATE CONSTRAINT deployment_rollback_operations_route_comparisons_check;

-- +goose Down
-- The column migration owns the constraint.
SELECT 1;
