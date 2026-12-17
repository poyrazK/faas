-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE project_rollback_http_recovery
    ADD COLUMN IF NOT EXISTS predecessor_id uuid,
    ADD COLUMN IF NOT EXISTS target_percent integer,
    ADD COLUMN IF NOT EXISTS gateway_boot_acks jsonb;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- Do not reinterpret an active split as a final cutover.
UPDATE project_rollback_http_recovery
SET generation = NULL, routing_committed_at = NULL, expected_gateways = '{}',
    acknowledged_gateways = '{}', gateways_applied_at = NULL, first_success_at = NULL,
    expires_at = NULL, next_notify_at = NULL
WHERE target_percent IS NOT NULL;
ALTER TABLE project_rollback_http_recovery DROP COLUMN target_percent, DROP COLUMN predecessor_id, DROP COLUMN gateway_boot_acks;
