-- migration-compat: expand
-- Drop the narrow CHECKs; the validated v2 ones allow every value they did.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_integrations DROP CONSTRAINT IF EXISTS outbound_integrations_credential_source_chk;
ALTER TABLE outbound_integrations DROP CONSTRAINT IF EXISTS outbound_customer_integration_policy_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- NOT VALID: rows with the 'gregale' source are deleted by the first migration's Down.
ALTER TABLE outbound_integrations ADD CONSTRAINT outbound_integrations_credential_source_chk
    CHECK (credential_source IN ('operator_env', 'customer_sealed')) NOT VALID;
ALTER TABLE outbound_integrations ADD CONSTRAINT outbound_customer_integration_policy_chk CHECK (
    owner_kind <> 'customer'
    OR (provider_auth_mode = 'managed'
        AND credential_source = 'customer_sealed'
        AND cardinality(allowed_methods) BETWEEN 1 AND 6
        AND cardinality(allowed_path_prefixes) BETWEEN 1 AND 32)) NOT VALID;
