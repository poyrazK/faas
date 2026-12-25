-- filename: 20261225071056200_api_key_market_call_scope.sql
-- migration-compat: expand
-- ADR-20261224104108: market:call lets a key call the services its
-- organization enabled in the marketplace, and nothing else.
-- Keep the database check aligned with api.validScopes. The widened check
-- replaces api_keys_scopes_vocab_v9_chk online under a new name, as
-- 20261225022833200 does.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'api_keys'::regclass AND conname = 'api_keys_scopes_vocab_v10_chk') THEN
  ALTER TABLE api_keys ADD CONSTRAINT api_keys_scopes_vocab_v10_chk CHECK (
    scopes <@ ARRAY[
        'admin', 'apps:read', 'deploy:write', 'secrets:read', 'secrets:write',
        'secrets:request', 'usage:read', 'env:read', 'env:write',
        'registry_credentials:read', 'registry_credentials:write',
        'upstreams:write', 'metrics:write', 'delayed_tasks:read',
        'delayed_tasks:write', 'events:publish', 'queues:send', 'queues:consume',
        'storage:manage', 'storage:read', 'storage:write', 'postgres:manage',
        'postgres:read', 'data:read', 'apps:invoke', 'market:call', 'github:manage', 'project_environments:read',
        'project_environments:qualify', 'protected_environments:direct', 'runs:read', 'runs:write',
        'sandboxes:read', 'sandboxes:write', 'sandboxes:identity', 'agent'
    ]::text[] AND cardinality(scopes) > 0
  ) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE api_keys VALIDATE CONSTRAINT api_keys_scopes_vocab_v10_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_scopes_vocab_v9_chk;
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM api_keys WHERE scopes && ARRAY['market:call']::text[]) THEN
  RAISE EXCEPTION 'revoke market:call API keys before rolling back this migration';
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'api_keys'::regclass AND conname = 'api_keys_scopes_vocab_v9_chk') THEN
  ALTER TABLE api_keys ADD CONSTRAINT api_keys_scopes_vocab_v9_chk CHECK (
    scopes <@ ARRAY[
        'admin', 'apps:read', 'deploy:write', 'secrets:read', 'secrets:write',
        'secrets:request', 'usage:read', 'env:read', 'env:write',
        'registry_credentials:read', 'registry_credentials:write',
        'upstreams:write', 'metrics:write', 'delayed_tasks:read',
        'delayed_tasks:write', 'events:publish', 'queues:send', 'queues:consume',
        'storage:manage', 'storage:read', 'storage:write', 'postgres:manage',
        'postgres:read', 'data:read', 'apps:invoke', 'github:manage', 'project_environments:read',
        'project_environments:qualify', 'protected_environments:direct', 'runs:read', 'runs:write',
        'sandboxes:read', 'sandboxes:write', 'sandboxes:identity', 'agent'
    ]::text[] AND cardinality(scopes) > 0
  ) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE api_keys VALIDATE CONSTRAINT api_keys_scopes_vocab_v9_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_scopes_vocab_v10_chk;
-- +goose StatementEnd
