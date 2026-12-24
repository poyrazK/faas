-- migration-compat: expand
-- Validate the CHECKs the previous migration added, in their own transaction.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_integrations VALIDATE CONSTRAINT outbound_integrations_credential_source_v2_chk;
ALTER TABLE outbound_integrations VALIDATE CONSTRAINT outbound_customer_integration_policy_v2_chk;

-- +goose Down
SELECT 1;
