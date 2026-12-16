-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE project_rollback_http_recovery
    ADD COLUMN predecessor_id uuid,
    ADD COLUMN target_percent integer;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- Do not reinterpret an active split as a final cutover.
UPDATE project_rollback_http_recovery
SET generation = NULL, routing_committed_at = NULL, expected_gateways = '{}',
    acknowledged_gateways = '{}', gateways_applied_at = NULL, first_success_at = NULL,
    expires_at = NULL, next_notify_at = NULL
WHERE target_percent IS NOT NULL;
ALTER TABLE project_rollback_http_recovery DROP COLUMN target_percent, DROP COLUMN predecessor_id;
