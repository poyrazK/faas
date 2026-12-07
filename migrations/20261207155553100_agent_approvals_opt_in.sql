-- filename: 20261207155553100_agent_approvals_opt_in.sql
-- migration-compat: expand
-- ADR-20261104140058 amendment 2026-12-06: approvals are opt-in. An account
-- may set the default categories of its connections that chose none, and
-- undo becomes a category a connection or an organization's floor may hold.
-- Both category CHECKs are widened under a new name NOT VALID and validated
-- before the old one is dropped; the previous apid never writes undo. Every
-- step is re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS account_agent_approval_defaults (
  account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
  categories text[] NOT NULL DEFAULT '{}'
    CHECK (categories <@ ARRAY['delete', 'production', 'credentials', 'billing', 'undo']::text[]),
  updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at))
);
COMMENT ON TABLE account_agent_approval_defaults IS
  'ADR-20261104140058 amendment 2026-12-06: the approval categories of an account''s agent connections that chose none; apid is the only writer.';

-- +goose StatementBegin
DO $grants$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
    GRANT SELECT, INSERT, UPDATE, DELETE ON account_agent_approval_defaults TO faas_runtime;
  END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $undo_category$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'api_key_approval_categories'::regclass
                 AND conname = 'api_key_approval_categories_categories_v2_check') THEN
    ALTER TABLE api_key_approval_categories ADD CONSTRAINT api_key_approval_categories_categories_v2_check
      CHECK (categories <@ ARRAY['delete', 'production', 'credentials', 'billing', 'undo']::text[]) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'org_agent_policies'::regclass
                 AND conname = 'org_agent_policies_approval_categories_v2_check') THEN
    ALTER TABLE org_agent_policies ADD CONSTRAINT org_agent_policies_approval_categories_v2_check
      CHECK (approval_categories <@ ARRAY['delete', 'production', 'credentials', 'billing', 'undo']::text[]) NOT VALID;
  END IF;
END
$undo_category$;
-- +goose StatementEnd

SET lock_timeout = '5s';
ALTER TABLE api_key_approval_categories VALIDATE CONSTRAINT api_key_approval_categories_categories_v2_check;
SET lock_timeout = '5s';
ALTER TABLE api_key_approval_categories DROP CONSTRAINT IF EXISTS api_key_approval_categories_categories_check;
SET lock_timeout = '5s';
ALTER TABLE org_agent_policies VALIDATE CONSTRAINT org_agent_policies_approval_categories_v2_check;
SET lock_timeout = '5s';
ALTER TABLE org_agent_policies DROP CONSTRAINT IF EXISTS org_agent_policies_approval_categories_check;

RESET lock_timeout;

-- +goose Down
SELECT 1;
