-- ADR-20261205140000: a project's private-registry credentials.

-- name: UpsertProjectRegistryCredential :execrows
INSERT INTO project_registry_credentials (account_id, project_id, registry, username, password_encrypted)
SELECT p.account_id, p.id, sqlc.arg(registry)::text, sqlc.arg(username)::text, sqlc.arg(password_encrypted)::bytea
FROM projects p
WHERE p.id = sqlc.arg(project_id)::uuid AND p.account_id = sqlc.arg(account_id)::uuid
ON CONFLICT (project_id, registry) DO UPDATE
SET username = EXCLUDED.username, password_encrypted = EXCLUDED.password_encrypted, updated_at = now();

-- name: GetProjectRegistryCredential :one
SELECT account_id, project_id, registry, username, password_encrypted, created_at, updated_at, last_used_at
FROM project_registry_credentials
WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid
  AND registry = sqlc.arg(registry)::text;

-- name: ListProjectRegistryCredentials :many
SELECT account_id, project_id, registry, username, password_encrypted, created_at, updated_at, last_used_at
FROM project_registry_credentials
WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid
ORDER BY registry;

-- name: DeleteProjectRegistryCredential :execrows
DELETE FROM project_registry_credentials
WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid
  AND registry = sqlc.arg(registry)::text;

-- name: ProjectRegistryCredentialQuota :one
SELECT count(*)::int AS n, coalesce(bool_or(registry = sqlc.arg(registry)::text), false)::bool AS present
FROM project_registry_credentials
WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid;

-- name: MarkProjectRegistryCredentialUsed :execrows
UPDATE project_registry_credentials SET last_used_at = now(), updated_at = now()
WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid
  AND registry = sqlc.arg(registry)::text;
