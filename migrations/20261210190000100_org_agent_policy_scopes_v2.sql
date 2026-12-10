-- filename: 20261210190000100_org_agent_policy_scopes_v2.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261208082038 amendment 2: an organization's agent policy may list
-- every grantable hosted MCP scope (api.MCPGrantableScopes). The first CHECK
-- allowed only the original four, so a policy listing env:write, usage:read
-- or data:read failed to save, and sandboxes:write is now grantable too. The
-- wider CHECK is added NOT VALID (every stored row already satisfies it);
-- 20261210190000200 validates it and drops the old one.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $scopes$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'org_agent_policies'::regclass AND conname = 'org_agent_policies_allowed_scopes_v2_check') THEN
    ALTER TABLE org_agent_policies ADD CONSTRAINT org_agent_policies_allowed_scopes_v2_check
      CHECK (allowed_scopes <@ ARRAY['deploy:write', 'secrets:request', 'storage:manage', 'postgres:manage',
        'env:write', 'usage:read', 'data:read', 'sandboxes:write']::text[]) NOT VALID;
  END IF;
END
$scopes$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE org_agent_policies DROP CONSTRAINT IF EXISTS org_agent_policies_allowed_scopes_v2_check;
