-- ADR-1139: secrets shared by every service of a project environment.

-- name: LockProjectEnvironmentForSecrets :one
-- Serializes writers of one environment's secret set so the count limit holds.
SELECT e.id FROM project_environments e
WHERE e.account_id = sqlc.arg(account_id)::uuid AND e.project_id = sqlc.arg(project_id)::uuid
  AND e.slug = sqlc.arg(environment_slug)::text
FOR UPDATE;

-- name: ProjectEnvironmentIDForSecrets :one
SELECT e.id FROM project_environments e
WHERE e.account_id = sqlc.arg(account_id)::uuid AND e.project_id = sqlc.arg(project_id)::uuid
  AND e.slug = sqlc.arg(environment_slug)::text;

-- name: CountProjectEnvironmentSecrets :one
-- The environment's key count and whether the written key is already one of them.
SELECT count(*)::bigint AS keys, coalesce(bool_or(key = sqlc.arg(key)::text), false)::bool AS exists
FROM project_environment_secrets
WHERE project_id = sqlc.arg(project_id)::uuid AND environment_slug = sqlc.arg(environment_slug)::text;

-- name: UpsertProjectEnvironmentSecret :one
INSERT INTO project_environment_secrets (account_id, project_id, environment_slug, key, ciphertext, kid, value_hash)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(project_id)::uuid, sqlc.arg(environment_slug)::text, sqlc.arg(key)::text,
        sqlc.arg(ciphertext)::bytea, sqlc.arg(kid)::text, sqlc.arg(value_hash)::text)
ON CONFLICT (project_id, environment_slug, key) DO UPDATE
    SET ciphertext = excluded.ciphertext, kid = excluded.kid, value_hash = excluded.value_hash,
        secret_version = project_environment_secrets.secret_version + 1, updated_at = now()
    WHERE project_environment_secrets.account_id = excluded.account_id
RETURNING account_id, project_id, environment_slug, key, kid, value_hash, secret_version, created_at, updated_at;

-- name: DeleteProjectEnvironmentSecret :execrows
DELETE FROM project_environment_secrets
WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid
  AND environment_slug = sqlc.arg(environment_slug)::text AND key = sqlc.arg(key)::text;

-- name: ListProjectEnvironmentSecrets :many
-- Metadata only: listings never carry ciphertext.
SELECT account_id, project_id, environment_slug, key, kid, value_hash, secret_version, created_at, updated_at,
    coalesce(value_changed_at, updated_at)::timestamptz AS value_changed_at
FROM project_environment_secrets
WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid
  AND environment_slug = sqlc.arg(environment_slug)::text
ORDER BY key;

-- name: ProjectEnvironmentSharedSecretGeneration :one
SELECT e.shared_secret_generation, EXISTS (
    SELECT 1 FROM project_environment_secrets s
    WHERE s.project_id = e.project_id AND s.environment_slug = e.slug
) AS has_shared_secrets
FROM project_environments e
WHERE e.account_id = sqlc.arg(account_id)::uuid AND e.project_id = sqlc.arg(project_id)::uuid
    AND e.slug = sqlc.arg(environment_slug)::text;

-- name: CopyProjectEnvironmentSecrets :execrows
-- An environment clone copies the source environment's shared secrets as it
-- copies app secrets: the envelope is not bound to an environment.
INSERT INTO project_environment_secrets (account_id, project_id, environment_slug, key, ciphertext, kid, value_hash, secret_version, value_changed_at)
SELECT s.account_id, s.project_id, sqlc.arg(target_slug)::text, s.key, s.ciphertext, s.kid, s.value_hash, s.secret_version,
       coalesce(s.value_changed_at, s.updated_at)
FROM project_environment_secrets s
WHERE s.account_id = sqlc.arg(account_id)::uuid AND s.project_id = sqlc.arg(project_id)::uuid
  AND s.environment_slug = sqlc.arg(source_slug)::text;

-- name: CompareAndSwapProjectSecretEnvelope :execrows
UPDATE project_environment_secrets p SET kid = sqlc.arg(replacement)::jsonb#>>'{0,kid}',
 ciphertext = decode(sqlc.arg(replacement)::jsonb#>>'{0,ciphertext}', 'base64')
WHERE p.account_id = split_part(sqlc.arg(document_id)::text, '/', 1)::uuid
 AND p.project_id = split_part(sqlc.arg(document_id)::text, '/', 2)::uuid
 AND p.environment_slug = split_part(sqlc.arg(document_id)::text, '/', 3)
 AND p.key = split_part(sqlc.arg(document_id)::text, '/', 4)
 AND release_secret_project_document(p) = sqlc.arg(previous)::jsonb;

-- name: ReadProjectEnvironmentCloneSharedSecrets :many
-- A full clone captures the source environment's shared secrets as sealed
-- envelopes (ADR-20261104120000 amendment 2026-11-21).
SELECT key, ciphertext, kid, value_hash, secret_version
FROM project_environment_secrets
WHERE account_id = sqlc.arg(account_id)::uuid AND project_id = sqlc.arg(project_id)::uuid
  AND environment_slug = sqlc.arg(environment_slug)::text
ORDER BY key;

-- name: ReadProjectEnvironmentCloneSecretRefs :many
SELECT r.app_id, r.key, r.secret_name
FROM app_environment_secret_refs r
JOIN apps a ON a.id = r.app_id AND a.account_id = r.account_id AND a.project_id = r.project_id
JOIN project_environments e ON e.id = r.environment_id AND e.project_id = r.project_id
WHERE r.account_id = sqlc.arg(account_id)::uuid AND r.project_id = sqlc.arg(project_id)::uuid
  AND e.slug = sqlc.arg(environment_slug)::text AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
ORDER BY r.app_id, r.key;

-- name: ReadProjectEnvironmentCloneSecretSuppressions :many
SELECT r.app_id, r.key
FROM app_environment_secret_ref_suppressions r
JOIN apps a ON a.id = r.app_id AND a.account_id = r.account_id AND a.project_id = r.project_id
JOIN project_environments e ON e.id = r.environment_id AND e.project_id = r.project_id
WHERE r.account_id = sqlc.arg(account_id)::uuid AND r.project_id = sqlc.arg(project_id)::uuid
  AND e.slug = sqlc.arg(environment_slug)::text AND a.status <> 'deleted' AND a.preview_of_slug IS NULL
ORDER BY r.app_id, r.key;

-- name: InsertProjectEnvironmentCloneSharedSecret :exec
-- The copy keeps the age of the source value it was captured from: the same
-- sealed envelope in another environment of the project (ADR-20261205144951).
INSERT INTO project_environment_secrets (account_id, project_id, environment_slug, key, ciphertext, kid, value_hash, secret_version, value_changed_at)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(project_id)::uuid, sqlc.arg(environment_slug)::text, sqlc.arg(key)::text,
        sqlc.arg(ciphertext)::bytea, sqlc.arg(kid)::text, sqlc.arg(value_hash)::text, sqlc.arg(secret_version)::bigint,
        (SELECT coalesce(src.value_changed_at, src.updated_at) FROM project_environment_secrets src
          WHERE src.account_id = sqlc.arg(account_id)::uuid AND src.project_id = sqlc.arg(project_id)::uuid
            AND src.key = sqlc.arg(key)::text AND src.ciphertext = sqlc.arg(ciphertext)::bytea
          ORDER BY src.value_changed_at NULLS LAST LIMIT 1));

-- name: InsertProjectEnvironmentCloneSecretRef :execrows
INSERT INTO app_environment_secret_refs (account_id, project_id, environment_id, app_id, scope, key, secret_name)
SELECT a.account_id, a.project_id, e.id, a.id, e.slug, sqlc.arg(key)::text, sqlc.arg(secret_name)::text
FROM apps a JOIN project_environments e ON e.project_id = a.project_id AND e.account_id = a.account_id
WHERE a.id = sqlc.arg(app_id)::uuid AND a.account_id = sqlc.arg(account_id)::uuid AND a.project_id = sqlc.arg(project_id)::uuid
  AND a.status <> 'deleted' AND e.slug = sqlc.arg(environment_slug)::text;

-- name: InsertProjectEnvironmentCloneSecretSuppression :execrows
INSERT INTO app_environment_secret_ref_suppressions (account_id, project_id, environment_id, app_id, scope, key)
SELECT a.account_id, a.project_id, e.id, a.id, e.slug, sqlc.arg(key)::text
FROM apps a JOIN project_environments e ON e.project_id = a.project_id AND e.account_id = a.account_id
WHERE a.id = sqlc.arg(app_id)::uuid AND a.account_id = sqlc.arg(account_id)::uuid AND a.project_id = sqlc.arg(project_id)::uuid
  AND a.status <> 'deleted' AND e.slug = sqlc.arg(environment_slug)::text;

-- name: ProjectEnvironmentConfigVersionsTarget :one
-- The environment whose configuration versions are listed must exist in the
-- account's project (ADR-20261128195037 §1.6).
SELECT e.id FROM project_environments e JOIN projects p ON p.id = e.project_id
WHERE p.account_id = sqlc.arg(account_id)::uuid AND p.id = sqlc.arg(project_id)::uuid
  AND e.slug = sqlc.arg(environment_slug)::text;

-- name: ListProjectEnvironmentConfigVersions :many
SELECT id, account_id, project_id, environment_slug, version, config_hash, config_json, created_at
FROM project_environment_config_versions
WHERE project_id = sqlc.arg(project_id)::uuid AND environment_slug = sqlc.arg(environment_slug)::text
ORDER BY version DESC
LIMIT sqlc.arg(row_limit)::int;
