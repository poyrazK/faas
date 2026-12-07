-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE pr_preview_sets ADD COLUMN IF NOT EXISTS response_verification jsonb;

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'oidc_exchanged_tokens'::regclass AND conname = 'oidc_exchanged_tokens_scopes_v3_check') THEN
  ALTER TABLE oidc_exchanged_tokens ADD CONSTRAINT oidc_exchanged_tokens_scopes_v3_check CHECK (
    scopes <@ ARRAY[
        'deploy:write', 'project_environments:read',
        'project_environments:qualify', 'previews:read', 'previews:verify'
    ]::text[] AND cardinality(scopes) > 0
  ) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE oidc_exchanged_tokens VALIDATE CONSTRAINT oidc_exchanged_tokens_scopes_v3_check;
ALTER TABLE oidc_exchanged_tokens DROP CONSTRAINT IF EXISTS oidc_exchanged_tokens_scopes_v2_check;

-- +goose Down
SET lock_timeout = '5s';
DELETE FROM oidc_exchanged_tokens WHERE scopes && ARRAY['previews:verify']::text[];

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'oidc_exchanged_tokens'::regclass AND conname = 'oidc_exchanged_tokens_scopes_v2_check') THEN
  ALTER TABLE oidc_exchanged_tokens ADD CONSTRAINT oidc_exchanged_tokens_scopes_v2_check CHECK (
    scopes <@ ARRAY[
        'deploy:write', 'project_environments:read',
        'project_environments:qualify', 'previews:read'
    ]::text[] AND cardinality(scopes) > 0
  ) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE oidc_exchanged_tokens VALIDATE CONSTRAINT oidc_exchanged_tokens_scopes_v2_check;
ALTER TABLE oidc_exchanged_tokens DROP CONSTRAINT IF EXISTS oidc_exchanged_tokens_scopes_v3_check;
ALTER TABLE pr_preview_sets DROP COLUMN IF EXISTS response_verification;
