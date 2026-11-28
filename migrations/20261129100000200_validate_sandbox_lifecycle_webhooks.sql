-- migration-compat: expand
-- ADR-20261129090000: validate the constraints added NOT VALID; validation
-- does not block writes.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_pause_reason_chk;
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_sandbox_session_fk;
ALTER TABLE app_webhooks VALIDATE CONSTRAINT app_webhooks_sandbox_scope_chk;
-- +goose Down
SELECT 1;
