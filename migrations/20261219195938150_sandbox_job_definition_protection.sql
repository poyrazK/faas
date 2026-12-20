-- filename: 20261219195938150_sandbox_job_definition_protection.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_job_definition_protections (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    version uuid NOT NULL DEFAULT gen_random_uuid(),
    policy jsonb NOT NULL CHECK (jsonb_typeof(policy) = 'object' AND policy @> '{"require_draft":true}'),
    PRIMARY KEY (account_id, name)
);

-- Preserve the policy version used at publication. Older writers have
-- no version and therefore cannot publish a protected name during rollout.
ALTER TABLE sandbox_job_definitions ADD COLUMN IF NOT EXISTS protection_version uuid;
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_sandbox_job_definition_protection() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.protection_version IS DISTINCT FROM (
        SELECT p.version FROM sandbox_job_definition_protections p
        WHERE p.account_id=NEW.account_id AND p.name=NEW.name
    ) THEN
        RAISE EXCEPTION 'sandbox job definition protection changed' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER sandbox_job_definition_protection_guard BEFORE INSERT ON sandbox_job_definitions
FOR EACH ROW EXECUTE FUNCTION guard_sandbox_job_definition_protection();

-- +goose Down
DROP TRIGGER IF EXISTS sandbox_job_definition_protection_guard ON sandbox_job_definitions;
DROP FUNCTION IF EXISTS guard_sandbox_job_definition_protection();
ALTER TABLE sandbox_job_definitions DROP COLUMN IF EXISTS protection_version;
DROP TABLE IF EXISTS sandbox_job_definition_protections;
