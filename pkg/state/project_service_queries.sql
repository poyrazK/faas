-- name: ProjectServiceAppIDs :many
SELECT id FROM apps
WHERE account_id = sqlc.arg(account_id) AND project_id = sqlc.arg(project_id)
  AND preview_of_slug IS NULL AND status <> 'deleted'
  AND translate(lower(workload_name), '_.', '--') = translate(lower(sqlc.arg(workload_name)::text), '_.', '--')
ORDER BY id
LIMIT 2;

-- name: DeploymentActivationServingMatches :one
SELECT (count(*) = 1 AND coalesce(bool_and(
  d.traffic_percent = 100 AND d.id IN (sqlc.arg(target_id)::uuid, sqlc.arg(expected_id)::uuid)
), false))::boolean AS matches
FROM deployments d
WHERE d.app_id = sqlc.arg(app_id)::uuid
  AND coalesce(nullif(d.scope, ''), 'default') = sqlc.arg(scope)::text
  AND d.status = 'live' AND d.deleted_at IS NULL AND d.traffic_percent > 0;

-- name: ProjectHasNamedStages :one
SELECT EXISTS (SELECT 1 FROM project_environments
WHERE project_id = sqlc.arg(project_id)::uuid AND slug NOT IN ('', 'default', 'production'))::boolean AS stages;

-- name: DeleteProjectCloneConfigurationOwnership :exec
-- The receipt restricts deleting its clone operation so cleanup can read it.
-- Callers hold the project lock and have checked that no clone is unfinished
-- and no stage is left, so nothing reads it again.
DELETE FROM project_environment_clone_configuration_ownership ownership
USING project_environment_clone_operations operation
WHERE operation.id = ownership.operation_id
  AND operation.account_id = sqlc.arg(account_id)::uuid AND operation.project_id = sqlc.arg(project_id)::uuid;

-- name: DeleteOwnedProject :execrows
DELETE FROM projects WHERE account_id = sqlc.arg(account_id)::uuid AND id = sqlc.arg(project_id)::uuid;

-- name: ProjectServiceHasDeletedApp :one
-- A deleted production member keeps its service name until it is purged, so
-- the name does not fall back to an app slug elsewhere (ErrProjectServiceDeleted).
SELECT EXISTS (
  SELECT 1 FROM apps
  WHERE account_id = sqlc.arg(account_id) AND project_id = sqlc.arg(project_id)
    AND preview_of_slug IS NULL AND status = 'deleted'
    AND translate(lower(workload_name), '_.', '--') = translate(lower(sqlc.arg(workload_name)::text), '_.', '--')
)::boolean AS deleted;

-- name: EnvironmentOnlyProjectAppIDs :many
-- A stage-owned head without any production admission is not a production
-- removal candidate. Keep legacy project members under the existing policy.
SELECT a.id::text FROM apps a
WHERE a.account_id = sqlc.arg(account_id) AND a.project_id = sqlc.arg(project_id)
  AND a.preview_of_slug IS NULL AND a.status <> 'deleted'
  AND coalesce(a.manifest->>'project_source_sha256', '') = ''
  AND (EXISTS (SELECT 1 FROM project_app_stage_admissions origin
    WHERE origin.app_id = a.id AND origin.project_id = a.project_id) OR EXISTS (
    SELECT 1 FROM project_environment_workload_heads h
    JOIN project_environments e ON e.id = h.environment_id
    WHERE h.app_id = a.id AND e.project_id = a.project_id AND e.slug <> 'production'
  ))
  AND NOT EXISTS (
    SELECT 1 FROM project_environment_workload_heads h
    JOIN project_environments e ON e.id = h.environment_id
    WHERE h.app_id = a.id AND e.project_id = a.project_id AND e.slug = 'production'
  )
  AND NOT EXISTS (
    SELECT 1 FROM deployments d WHERE d.app_id = a.id AND d.scope IN ('', 'default', 'production')
  )
ORDER BY a.id;

-- name: ProjectEnvironmentAppIDs :many
SELECT a.id::text FROM apps a
WHERE a.account_id = sqlc.arg(account_id) AND a.project_id = sqlc.arg(project_id)
  AND a.preview_of_slug IS NULL AND a.status <> 'deleted'
  AND CASE WHEN sqlc.arg(environment)::text = 'production' THEN NOT (
    coalesce(a.manifest->>'project_source_sha256', '') = ''
    AND (EXISTS (SELECT 1 FROM project_app_stage_admissions origin
      WHERE origin.app_id = a.id AND origin.project_id = a.project_id) OR EXISTS (
      SELECT 1 FROM project_environment_workload_heads h
      JOIN project_environments e ON e.id = h.environment_id
      WHERE h.app_id = a.id AND e.project_id = a.project_id AND e.slug <> 'production'
    ))
    AND NOT EXISTS (
      SELECT 1 FROM project_environment_workload_heads h
      JOIN project_environments e ON e.id = h.environment_id
      WHERE h.app_id = a.id AND e.project_id = a.project_id AND e.slug = 'production'
    )
    AND NOT EXISTS (SELECT 1 FROM deployments d WHERE d.app_id = a.id AND d.scope IN ('', 'default', 'production'))
  ) ELSE (
    EXISTS (
      SELECT 1 FROM project_environment_workload_heads h
      JOIN project_environments e ON e.id = h.environment_id
      WHERE h.app_id = a.id AND e.project_id = a.project_id AND e.slug = sqlc.arg(environment)::text
    ) OR EXISTS (SELECT 1 FROM deployments d WHERE d.app_id = a.id AND d.scope = sqlc.arg(environment)::text AND d.deleted_at IS NULL)
  ) END
ORDER BY a.id;

-- name: ReadProjectReleaseStart :many
-- One row per production app (ADR-20261223170000). Values never leave the
-- database: variables and secrets are compared by digest.
SELECT a.id::text AS app_id, a.slug,
  coalesce((a.manifest->>'revision_pin_ttl_seconds')::int, 0)::int AS retention_seconds,
  coalesce((SELECT jsonb_agg(jsonb_build_object('id', d.id, 'scope', coalesce(nullif(d.scope, ''), 'default'), 'percent', d.traffic_percent) ORDER BY d.id)
    FROM deployments d WHERE d.app_id = a.id AND d.status = 'live' AND d.deleted_at IS NULL AND d.traffic_percent > 0
      AND d.scope IN ('', 'default', 'production')), '[]'::jsonb)::jsonb AS deployments,
  coalesce((SELECT jsonb_agg(jsonb_build_object('scope', e.scope, 'key', e.key, 'digest', md5(e.value)) ORDER BY e.scope, e.key)
    FROM app_envs e WHERE e.app_id = a.id AND e.scope IN ('default', 'production')), '[]'::jsonb)::jsonb AS variables,
  coalesce((SELECT jsonb_agg(jsonb_build_object('scope', s.scope, 'key', s.key, 'digest', coalesce(s.value_hash, md5(s.ciphertext)),
      'managed', CASE WHEN s.managed_postgres_binding_id IS NOT NULL THEN 'postgres' WHEN s.managed_object_storage_credential_id IS NOT NULL THEN 'object_storage' ELSE '' END) ORDER BY s.scope, s.key)
    FROM app_secrets s WHERE s.app_id = a.id AND s.scope IN ('default', 'production')), '[]'::jsonb)::jsonb AS secrets,
  (SELECT count(*) FROM app_envs e WHERE e.app_id = a.id)::int AS variable_count,
  (SELECT count(*) FROM app_secrets s WHERE s.app_id = a.id
    AND s.managed_postgres_binding_id IS NULL AND s.managed_object_storage_credential_id IS NULL)::int AS secret_count,
  coalesce((SELECT jsonb_agg(jsonb_build_object('id', b.id, 'scope', b.scope, 'key', b.environment_key, 'database', b.database_id, 'access', b.access,
      'blocked', CASE WHEN b.access NOT IN ('read_write', 'read_only', 'replica_only', 'migration', 'session') THEN 'access'
        WHEN EXISTS (SELECT 1 FROM native_postgres_binding_timeouts t WHERE t.binding_id = b.id
          AND (t.statement_timeout_ms > 0 OR t.lock_timeout_ms > 0 OR t.idle_in_transaction_session_timeout_ms > 0)) THEN 'timeouts'
        WHEN b.state <> 'ready' OR b.rotation_previous_generation IS NOT NULL OR b.cutover_id IS NOT NULL THEN 'not_ready' ELSE '' END) ORDER BY b.scope, b.environment_key)
    FROM managed_postgres_bindings b WHERE b.app_id = a.id AND b.scope IN ('default', 'production') AND b.state <> 'deleted'), '[]'::jsonb)::jsonb AS postgres_bindings,
  (SELECT count(*) FROM managed_postgres_bindings b WHERE b.app_id = a.id AND b.state <> 'deleted')::int AS postgres_binding_count,
  coalesce((SELECT jsonb_agg(jsonb_build_object('id', c.id, 'scope', c.managed_scope, 'key', c.managed_prefix, 'bucket', b.id, 'name', b.name,
      'permission', c.permission, 'key_prefix', coalesce(c.key_prefix, ''), 'keyless', c.keyless, 'ready', b.state = 'ready',
      'bucket_keys', (SELECT count(*) FROM object_storage_s3_credentials k WHERE k.bucket_id = b.id AND k.status = 'active' AND k.rotation_parent_id IS NULL AND k.url_request IS NULL))
      ORDER BY c.managed_scope, c.managed_prefix)
    FROM object_storage_s3_credentials c JOIN object_buckets b ON b.id = c.bucket_id
    WHERE c.managed_app_id = a.id AND c.managed_scope IN ('default', 'production') AND c.status = 'active'
      AND c.rotation_parent_id IS NULL AND c.url_request IS NULL), '[]'::jsonb)::jsonb AS bucket_bindings,
  ARRAY(SELECT d.name FROM object_buckets d JOIN object_buckets p ON p.app_id = d.app_id AND p.name = d.name AND p.scope = 'production' AND p.state <> 'deleted'
    WHERE d.app_id = a.id AND d.scope = 'default' AND d.state NOT IN ('deleting', 'deleted') ORDER BY d.name)::text[] AS bucket_clashes,
  -- A clone records its source buckets with their scope, and holds a write
  -- fence on them, until it is ready or cleaned up.
  EXISTS (SELECT 1 FROM object_buckets d WHERE d.app_id = a.id AND d.scope = 'default' AND d.state NOT IN ('deleting', 'deleted')
    AND (EXISTS (SELECT 1 FROM object_bucket_write_fences f WHERE f.bucket_id = d.id)
      OR EXISTS (SELECT 1 FROM project_environment_clone_operations o WHERE o.project_id = a.project_id AND o.source_environment IN ('default', 'production')
        AND o.status IN ('pending', 'capturing', 'copying', 'publishing', 'compensating')))) AS buckets_cloning,
  coalesce((SELECT jsonb_agg(jsonb_build_object('id', y.id, 'scope', y.scope, 'source', y.source_ref,
      'running', y.lease_until IS NOT NULL AND y.lease_until > clock_timestamp()) ORDER BY y.id)
    FROM secret_syncs y WHERE y.app_id = a.id AND y.scope IN ('default', 'production')), '[]'::jsonb)::jsonb AS secret_syncs,
  array_remove(ARRAY[
    CASE WHEN EXISTS (SELECT 1 FROM customer_operation_definitions o WHERE o.app_id = a.id AND o.scope = 'default') THEN 'operations' END,
    CASE WHEN EXISTS (SELECT 1 FROM app_mcp_readiness_policies p WHERE p.app_id = a.id) THEN 'mcp_readiness' END,
    CASE WHEN EXISTS (SELECT 1 FROM app_binding_release_policies p WHERE p.app_id = a.id AND p.scope IN ('default', 'production') AND p.mode = 'enforce') THEN 'binding_policy' END
  ], NULL)::text[] AS connections
FROM apps a
WHERE a.account_id = sqlc.arg(account_id)::uuid AND a.project_id = sqlc.arg(project_id)::uuid
  AND a.status <> 'deleted' AND coalesce(a.preview_of_slug, '') = ''
  AND a.id = ANY(sqlc.arg(app_ids)::uuid[])
ORDER BY a.slug;

-- name: DeleteStaleProjectReleaseStartVariables :exec
-- Removes production values the default lane does not have, or has with other
-- content. Production does not serve them; the caller confirmed the replacement.
DELETE FROM app_envs p WHERE p.app_id = ANY(sqlc.arg(app_ids)::uuid[]) AND p.scope = 'production'
  AND NOT EXISTS (SELECT 1 FROM app_envs d WHERE d.app_id = p.app_id AND d.scope = 'default' AND d.key = p.key AND d.value = p.value);

-- name: DeleteStaleProjectReleaseStartSecrets :exec
DELETE FROM app_secrets p WHERE p.app_id = ANY(sqlc.arg(app_ids)::uuid[]) AND p.scope = 'production'
  AND p.managed_postgres_binding_id IS NULL AND p.managed_object_storage_credential_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM app_secrets d WHERE d.app_id = p.app_id AND d.scope = 'default' AND d.key = p.key
    AND coalesce(d.value_hash, md5(d.ciphertext)) = coalesce(p.value_hash, md5(p.ciphertext)));

-- name: CopyProjectReleaseStartVariables :many
INSERT INTO app_envs (account_id, app_id, scope, key, value)
SELECT e.account_id, e.app_id, 'production', e.key, e.value
FROM app_envs e WHERE e.app_id = ANY(sqlc.arg(app_ids)::uuid[]) AND e.scope = 'default'
ORDER BY e.app_id, e.key
ON CONFLICT (app_id, scope, key) DO NOTHING
RETURNING app_id::text AS app_id, key;

-- name: CopyProjectReleaseStartSecrets :many
INSERT INTO app_secrets (account_id, app_id, scope, key, ciphertext, kid, value_hash, secret_version, secret_class, value_changed_at)
SELECT s.account_id, s.app_id, 'production', s.key, s.ciphertext, s.kid, s.value_hash, s.secret_version, s.secret_class, coalesce(s.value_changed_at, s.updated_at)
FROM app_secrets s WHERE s.app_id = ANY(sqlc.arg(app_ids)::uuid[]) AND s.scope = 'default'
  AND s.managed_postgres_binding_id IS NULL AND s.managed_object_storage_credential_id IS NULL
ORDER BY s.app_id, s.key
ON CONFLICT (app_id, scope, key) DO NOTHING
RETURNING app_id::text AS app_id, key;

-- name: DeleteCopiedProjectReleaseStartVariables :exec
DELETE FROM app_envs e USING (SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id, unnest(sqlc.arg(keys)::text[]) AS key) copied
WHERE e.app_id = copied.app_id AND e.key = copied.key AND e.scope = 'production';

-- name: DeleteCopiedProjectReleaseStartSecrets :exec
DELETE FROM app_secrets s USING (SELECT unnest(sqlc.arg(app_ids)::uuid[]) AS app_id, unnest(sqlc.arg(keys)::text[]) AS key) copied
WHERE s.app_id = copied.app_id AND s.key = copied.key AND s.scope = 'production'
  AND s.managed_postgres_binding_id IS NULL AND s.managed_object_storage_credential_id IS NULL;

-- The binding reconciler revokes these. A current lease is kept, so a login
-- still being made is not revoked before it exists.
-- name: MarkProjectReleaseStartBindingsDeleting :exec
UPDATE managed_postgres_bindings SET state = 'deleting', attempt_count = 0, last_error_code = NULL, retry_at = clock_timestamp(), updated_at = clock_timestamp()
WHERE id = ANY(sqlc.arg(ids)::uuid[]) AND account_id = sqlc.arg(account_id)::uuid AND scope = 'production' AND state NOT IN ('deleting', 'deleted');

-- Taken before any value or app lock, as a bucket binding is created.
-- name: LockProjectReleaseStartBuckets :exec
SELECT b.id FROM object_buckets b JOIN apps a ON a.id = b.app_id
WHERE a.account_id = sqlc.arg(account_id)::uuid AND a.project_id = sqlc.arg(project_id)::uuid
  AND b.scope = 'default' AND b.state NOT IN ('deleting', 'deleted')
ORDER BY b.id FOR UPDATE OF b;

-- Deploys, clones and new bindings look for a bucket in their own scope.
-- name: MoveProjectReleaseStartBuckets :exec
UPDATE object_buckets SET scope = 'production'
WHERE app_id = ANY(sqlc.arg(app_ids)::uuid[]) AND scope = 'default' AND state NOT IN ('deleting', 'deleted');

-- Holds off runs, which lease the sync first, until the release commits.
-- name: LockProjectReleaseStartSyncs :exec
SELECT y.id FROM secret_syncs y JOIN apps a ON a.id = y.app_id
WHERE a.account_id = sqlc.arg(account_id)::uuid AND a.project_id = sqlc.arg(project_id)::uuid AND y.scope = 'default'
ORDER BY y.id FOR NO KEY UPDATE OF y;

-- A sync's values are ordinary secrets the start already copied; from here on
-- it owns and updates the production ones. Dropping an expired lease keeps a run
-- that lost it from recording its outcome.
-- name: MoveProjectReleaseStartSyncs :exec
WITH moved AS (
  UPDATE secret_syncs SET scope = 'production', lease_owner = NULL, lease_until = NULL, updated_at = now()
  WHERE app_id = ANY(sqlc.arg(app_ids)::uuid[]) AND scope = 'default'
  RETURNING id, app_id
)
UPDATE secret_sync_keys k SET target = 'app:' || moved.app_id::text || ':production'
FROM moved WHERE k.sync_id = moved.id AND k.target = 'app:' || moved.app_id::text || ':default';

-- name: AppScopeHasLiveDeployment :one
SELECT EXISTS (SELECT 1 FROM deployments d WHERE d.app_id = sqlc.arg(app_id)::uuid AND d.scope = sqlc.arg(scope)::text
  AND d.status = 'live' AND d.deleted_at IS NULL);

-- name: EnsureAppRuntimeConfigChange :exec
INSERT INTO app_runtime_config_changes(app_id, changed_at) VALUES (sqlc.arg(app_id)::uuid, clock_timestamp())
ON CONFLICT (app_id) DO NOTHING;

-- name: AppRevisionPinTTL :one
SELECT coalesce((manifest->>'revision_pin_ttl_seconds')::int, 0)::int FROM apps WHERE id = sqlc.arg(app_id)::uuid;
