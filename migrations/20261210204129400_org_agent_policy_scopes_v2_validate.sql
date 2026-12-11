-- filename: 20261210204129400_org_agent_policy_scopes_v2_validate.sql
-- migration-compat: expand
-- ADR-20261208082038 amendment 2: validates the wider allowed_scopes CHECK
-- added NOT VALID by 20261210204129300, then drops the four-scope one it
-- replaces. Each step is its own transaction, so the validation scans under a
-- lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE org_agent_policies VALIDATE CONSTRAINT org_agent_policies_allowed_scopes_v2_check;

ALTER TABLE org_agent_policies DROP CONSTRAINT IF EXISTS org_agent_policies_allowed_scopes_check;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $scopes$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'org_agent_policies'::regclass AND conname = 'org_agent_policies_allowed_scopes_check') THEN
    ALTER TABLE org_agent_policies ADD CONSTRAINT org_agent_policies_allowed_scopes_check
      CHECK (allowed_scopes <@ ARRAY['deploy:write', 'secrets:request', 'storage:manage', 'postgres:manage']::text[]) NOT VALID;
  END IF;
END
$scopes$;
-- +goose StatementEnd
