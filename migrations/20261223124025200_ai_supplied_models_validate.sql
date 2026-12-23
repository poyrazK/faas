-- migration-compat: expand
-- Validate the CHECKs the previous migration widened, in their own transaction.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_integrations VALIDATE CONSTRAINT outbound_integrations_credential_source_chk;
ALTER TABLE outbound_integrations VALIDATE CONSTRAINT outbound_customer_integration_policy_chk;

-- +goose Down
SELECT 1;
