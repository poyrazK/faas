-- name: SetAPIKeyAgentClient :exec
-- ADR-20261030133644: names the agent client of one of the account's keys.
-- The first write wins; another account's key is left alone.
INSERT INTO api_key_agent_clients (key_id, account_id, client_name, client_site)
SELECT k.id, k.account_id, sqlc.arg(client_name)::text, sqlc.arg(client_site)::text
FROM api_keys k
WHERE k.id = sqlc.arg(key_id)::uuid AND k.account_id = sqlc.arg(account_id)::uuid
ON CONFLICT (key_id) DO NOTHING;

-- name: ListAPIKeyAgentClients :many
-- The named agent clients of the account's usable keys.
SELECT c.key_id, c.client_name, c.client_site
FROM api_key_agent_clients c
JOIN api_keys k ON k.id = c.key_id
WHERE c.account_id = sqlc.arg(account_id)::uuid
  AND k.status IN ('active', 'grace')
  AND (k.expires_at IS NULL OR k.expires_at > now())
ORDER BY c.key_id;

-- name: PutAgentGitHubActionsTrust :one
-- ADR-20261211105719: attaches (or replaces) the GitHub Actions trust of one
-- of the account's active keys. No row when the key is not the account's or
-- is no longer active.
INSERT INTO agent_github_actions_trusts
    (key_id, account_id, repository, repository_id, repository_owner_id, workflow_path, ref)
SELECT k.id, k.account_id, sqlc.arg(repository)::text, sqlc.arg(repository_id)::bigint,
       sqlc.arg(repository_owner_id)::bigint, sqlc.arg(workflow_path)::text, sqlc.arg(ref)::text
FROM api_keys k
WHERE k.id = sqlc.arg(key_id)::uuid AND k.account_id = sqlc.arg(account_id)::uuid
  AND k.status = 'active' AND (k.expires_at IS NULL OR k.expires_at > now())
ON CONFLICT (key_id) DO UPDATE
   SET repository = EXCLUDED.repository,
       repository_id = EXCLUDED.repository_id,
       repository_owner_id = EXCLUDED.repository_owner_id,
       workflow_path = EXCLUDED.workflow_path,
       ref = EXCLUDED.ref,
       updated_at = now()
RETURNING key_id, account_id, repository, repository_id, repository_owner_id, workflow_path, ref, created_at, updated_at;

-- name: GetAgentGitHubActionsTrust :one
-- ADR-20261211105719: the trust the OIDC exchange verifies a run against, and
-- its key's scopes, which a run may narrow (amendment 1).
SELECT t.key_id, t.account_id, t.repository, t.repository_id, t.repository_owner_id, t.workflow_path, t.ref,
       t.created_at, t.updated_at, k.scopes AS key_scopes
FROM agent_github_actions_trusts t
JOIN api_keys k ON k.id = t.key_id
WHERE t.key_id = sqlc.arg(key_id)::uuid;
