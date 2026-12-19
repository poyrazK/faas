-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Standalone checked rollbacks use the same gateway barrier. The mandatory
-- rollback_id still owns the receipt and controls its lifetime.
ALTER TABLE project_rollback_http_recovery ALTER COLUMN operation_id DROP NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM project_rollback_http_recovery WHERE operation_id IS NULL;
ALTER TABLE project_rollback_http_recovery ALTER COLUMN operation_id SET NOT NULL;
