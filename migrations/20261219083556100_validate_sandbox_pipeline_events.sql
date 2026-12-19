-- filename: 20261219083556100_validate_sandbox_pipeline_events.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_scope_chk;

-- +goose Down
SELECT 1;
