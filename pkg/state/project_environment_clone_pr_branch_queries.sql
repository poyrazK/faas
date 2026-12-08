-- A pull request's environment branch copies production's plain values, then
-- each app's pr-preview values and secrets over them, and no production
-- secret (ADR-20261113121342 amendment 2026-12-03b). value_scopes maps the
-- clone's apps to their source scopes, as the clone's other copies use it.

-- name: ProjectHasEnvironmentSlug :one
SELECT EXISTS (
  SELECT 1 FROM project_environments
   WHERE account_id=sqlc.arg(account_id)::uuid AND project_id=sqlc.arg(project_id)::uuid AND slug=sqlc.arg(slug)::text
)::boolean AS present;

-- What a pull request's branch copies per app: the source's plain values plus
-- the pr-preview ones (an upper bound: an overlaid key replaces a copied one),
-- and the pr-preview secrets that are not managed credentials.
-- name: PullRequestBranchCloneQuota :many
SELECT a.slug,
 (SELECT count(*) FROM app_envs v WHERE v.app_id=a.id
   AND (v.scope=(sqlc.arg(value_scopes)::jsonb ->> a.id::text) OR (sqlc.arg(overlay)::boolean AND v.scope='pr-preview')))::bigint AS copied_values,
 (SELECT count(*) FROM app_secrets s WHERE sqlc.arg(overlay)::boolean AND s.app_id=a.id AND s.scope='pr-preview'
   AND s.managed_postgres_binding_id IS NULL AND s.managed_object_storage_credential_id IS NULL)::bigint AS copied_secrets
FROM apps a WHERE a.account_id=sqlc.arg(account_id)::uuid AND a.project_id=sqlc.arg(project_id)::uuid AND a.status<>'deleted'
ORDER BY a.slug;

-- name: CopyPullRequestBranchPreviewValues :execrows
INSERT INTO app_envs (account_id, app_id, scope, key, value)
SELECT e.account_id, e.app_id, sqlc.arg(target_slug)::text, e.key, e.value
  FROM app_envs e JOIN apps a ON a.id=e.app_id
 WHERE a.account_id=sqlc.arg(account_id)::uuid AND a.project_id=sqlc.arg(project_id)::uuid
   AND a.status<>'deleted' AND a.preview_of_slug IS NULL
   AND e.scope='pr-preview' AND (sqlc.arg(value_scopes)::jsonb ? a.id::text)
ON CONFLICT (app_id, scope, key) DO UPDATE SET value=EXCLUDED.value, updated_at=now();

-- name: CopyPullRequestBranchPreviewSecrets :execrows
INSERT INTO app_secrets (account_id, app_id, scope, key, ciphertext, kid, value_hash, secret_version, secret_class, value_changed_at)
SELECT s.account_id, s.app_id, sqlc.arg(target_slug)::text, s.key, s.ciphertext, s.kid, s.value_hash, s.secret_version, s.secret_class,
       coalesce(s.value_changed_at, s.updated_at)
  FROM app_secrets s JOIN apps a ON a.id=s.app_id
 WHERE a.account_id=sqlc.arg(account_id)::uuid AND a.project_id=sqlc.arg(project_id)::uuid
   AND a.status<>'deleted' AND a.preview_of_slug IS NULL
   AND s.scope='pr-preview' AND (sqlc.arg(value_scopes)::jsonb ? a.id::text)
   AND s.managed_postgres_binding_id IS NULL AND s.managed_object_storage_credential_id IS NULL;
