-- name: PutKey :execrows
-- Zero rows: the app is not live in the account.
INSERT INTO data_api_mcp_keys (app_id,sealed_key,subject,read_only,updated_at)
 SELECT a.id,sqlc.arg(sealed_key)::bytea,sqlc.arg(subject)::text,sqlc.arg(read_only)::boolean,now()
 FROM apps a
 WHERE a.id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
 ON CONFLICT (app_id) DO UPDATE SET sealed_key=EXCLUDED.sealed_key,subject=EXCLUDED.subject,read_only=EXCLUDED.read_only,updated_at=now();

-- name: GetKey :one
SELECT k.sealed_key,k.subject,k.read_only,k.updated_at,k.agents_only_listed
 FROM data_api_mcp_keys k JOIN apps a ON a.id=k.app_id
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL;

-- name: DeleteKey :exec
DELETE FROM data_api_mcp_keys k USING apps a
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND a.id=k.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid;

-- name: SetAgentsOnlyListed :execrows
-- Zero rows: the tools are off, or the app is not live in the account.
UPDATE data_api_mcp_keys k SET agents_only_listed=sqlc.arg(only_listed)::boolean, updated_at=now()
 FROM apps a
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND a.id=k.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL;

-- name: LockKeyForScopes :one
-- Serializes scope changes on one API so the per-API cap holds.
SELECT k.app_id::text AS app_id
 FROM data_api_mcp_keys k JOIN apps a ON a.id=k.app_id
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
 FOR UPDATE OF k;

-- name: CountOtherAgentScopes :one
SELECT count(*)::int FROM data_api_mcp_agent_scopes
 WHERE app_id=sqlc.arg(app_id)::text::uuid AND connection_id<>sqlc.arg(connection_id)::text::uuid;

-- name: PutAgentScope :execrows
-- Zero rows: the tools are off, or the app is not live in the account. A
-- name taken by another connection fails the (app_id, name) constraint.
INSERT INTO data_api_mcp_agent_scopes (app_id,connection_id,name,relations,functions,subject,read_only,created_at,updated_at)
 SELECT k.app_id,sqlc.arg(connection_id)::text::uuid,sqlc.arg(name)::text,sqlc.arg(relations)::text[],sqlc.arg(functions)::text[],sqlc.arg(subject)::text,sqlc.arg(read_only)::boolean,now(),now()
 FROM data_api_mcp_keys k JOIN apps a ON a.id=k.app_id
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
 ON CONFLICT (app_id, connection_id) DO UPDATE SET name=EXCLUDED.name,relations=EXCLUDED.relations,functions=EXCLUDED.functions,subject=EXCLUDED.subject,read_only=EXCLUDED.read_only,updated_at=now();

-- name: ListAgentScopes :many
SELECT s.connection_id::text AS connection_id,s.name,s.relations,s.functions,s.subject,s.read_only,s.created_at,s.updated_at
 FROM data_api_mcp_agent_scopes s JOIN apps a ON a.id=s.app_id
 WHERE s.app_id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
 ORDER BY s.name;

-- name: GetAgentScope :one
SELECT s.connection_id::text AS connection_id,s.name,s.relations,s.functions,s.subject,s.read_only,s.created_at,s.updated_at
 FROM data_api_mcp_agent_scopes s JOIN apps a ON a.id=s.app_id
 WHERE s.app_id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
   AND s.connection_id=sqlc.arg(connection_id)::text::uuid;

-- name: DeleteAgentScope :execrows
DELETE FROM data_api_mcp_agent_scopes s USING apps a
 WHERE s.app_id=sqlc.arg(app_id)::text::uuid AND a.id=s.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid AND s.name=sqlc.arg(name)::text;

-- name: MoveAgentScope :execrows
UPDATE data_api_mcp_agent_scopes s SET connection_id=sqlc.arg(to_connection_id)::text::uuid, updated_at=now()
  FROM apps a
 WHERE s.app_id=sqlc.arg(app_id)::text::uuid AND a.id=s.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid
   AND s.connection_id=sqlc.arg(from_connection_id)::text::uuid
   AND NOT EXISTS (SELECT 1 FROM data_api_mcp_agent_scopes t WHERE t.app_id=s.app_id AND t.connection_id=sqlc.arg(to_connection_id)::text::uuid);

-- Stage keys (ADR-590 amendment 2026-12-18): one per app and stage
-- environment of the app's project. Production's key stays above.

-- name: PutEnvironmentKey :execrows
-- Zero rows: the app is not live in the account, or the environment is not
-- in the app's project.
INSERT INTO data_api_mcp_environment_keys (app_id,environment_id,sealed_key,subject,read_only,updated_at)
 SELECT a.id,e.id,sqlc.arg(sealed_key)::bytea,sqlc.arg(subject)::text,sqlc.arg(read_only)::boolean,now()
 FROM apps a JOIN project_environments e ON e.project_id=a.project_id AND e.account_id=a.account_id
 WHERE a.id=sqlc.arg(app_id)::text::uuid AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
   AND e.id=sqlc.arg(environment_id)::text::uuid
 ON CONFLICT (app_id, environment_id) DO UPDATE SET sealed_key=EXCLUDED.sealed_key,subject=EXCLUDED.subject,read_only=EXCLUDED.read_only,updated_at=now();

-- name: GetEnvironmentKey :one
SELECT k.sealed_key,k.subject,k.read_only,k.updated_at,k.agents_only_listed
 FROM data_api_mcp_environment_keys k JOIN apps a ON a.id=k.app_id
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND k.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL;

-- name: DeleteEnvironmentKey :exec
DELETE FROM data_api_mcp_environment_keys k USING apps a
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND k.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.id=k.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid;

-- name: SetEnvironmentAgentsOnlyListed :execrows
UPDATE data_api_mcp_environment_keys k SET agents_only_listed=sqlc.arg(only_listed)::boolean, updated_at=now()
 FROM apps a
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND k.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.id=k.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL;

-- name: LockEnvironmentKeyForScopes :one
SELECT k.app_id::text AS app_id
 FROM data_api_mcp_environment_keys k JOIN apps a ON a.id=k.app_id
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND k.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
 FOR UPDATE OF k;

-- name: CountOtherEnvironmentAgentScopes :one
SELECT count(*)::int FROM data_api_mcp_environment_agent_scopes
 WHERE app_id=sqlc.arg(app_id)::text::uuid AND environment_id=sqlc.arg(environment_id)::text::uuid
   AND connection_id<>sqlc.arg(connection_id)::text::uuid;

-- name: PutEnvironmentAgentScope :execrows
INSERT INTO data_api_mcp_environment_agent_scopes (app_id,environment_id,connection_id,name,relations,functions,subject,read_only,created_at,updated_at)
 SELECT k.app_id,k.environment_id,sqlc.arg(connection_id)::text::uuid,sqlc.arg(name)::text,sqlc.arg(relations)::text[],sqlc.arg(functions)::text[],sqlc.arg(subject)::text,sqlc.arg(read_only)::boolean,now(),now()
 FROM data_api_mcp_environment_keys k JOIN apps a ON a.id=k.app_id
 WHERE k.app_id=sqlc.arg(app_id)::text::uuid AND k.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
 ON CONFLICT (app_id, environment_id, connection_id) DO UPDATE SET name=EXCLUDED.name,relations=EXCLUDED.relations,functions=EXCLUDED.functions,subject=EXCLUDED.subject,read_only=EXCLUDED.read_only,updated_at=now();

-- name: ListEnvironmentAgentScopes :many
SELECT s.connection_id::text AS connection_id,s.name,s.relations,s.functions,s.subject,s.read_only,s.created_at,s.updated_at
 FROM data_api_mcp_environment_agent_scopes s JOIN apps a ON a.id=s.app_id
 WHERE s.app_id=sqlc.arg(app_id)::text::uuid AND s.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
 ORDER BY s.name;

-- name: GetEnvironmentAgentScope :one
SELECT s.connection_id::text AS connection_id,s.name,s.relations,s.functions,s.subject,s.read_only,s.created_at,s.updated_at
 FROM data_api_mcp_environment_agent_scopes s JOIN apps a ON a.id=s.app_id
 WHERE s.app_id=sqlc.arg(app_id)::text::uuid AND s.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.account_id=sqlc.arg(account_id)::text::uuid AND a.deleted_at IS NULL
   AND s.connection_id=sqlc.arg(connection_id)::text::uuid;

-- name: DeleteEnvironmentAgentScope :execrows
DELETE FROM data_api_mcp_environment_agent_scopes s USING apps a
 WHERE s.app_id=sqlc.arg(app_id)::text::uuid AND s.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.id=s.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid AND s.name=sqlc.arg(name)::text;

-- name: MoveEnvironmentAgentScope :execrows
UPDATE data_api_mcp_environment_agent_scopes s SET connection_id=sqlc.arg(to_connection_id)::text::uuid, updated_at=now()
  FROM apps a
 WHERE s.app_id=sqlc.arg(app_id)::text::uuid AND s.environment_id=sqlc.arg(environment_id)::text::uuid
   AND a.id=s.app_id AND a.account_id=sqlc.arg(account_id)::text::uuid
   AND s.connection_id=sqlc.arg(from_connection_id)::text::uuid
   AND NOT EXISTS (SELECT 1 FROM data_api_mcp_environment_agent_scopes t WHERE t.app_id=s.app_id AND t.environment_id=s.environment_id AND t.connection_id=sqlc.arg(to_connection_id)::text::uuid);
