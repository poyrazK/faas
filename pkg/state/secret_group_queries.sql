-- ADR-20261130214124: secret groups shared across projects and apps.

-- name: LockSecretGroupOwner :exec
-- Serializes group creation in one namespace so the group count limit holds.
SELECT pg_advisory_xact_lock(hashtextextended('secret-groups:' || sqlc.arg(account_id)::uuid::text, 0));

-- name: CountSecretGroups :one
SELECT count(*)::bigint FROM secret_groups WHERE account_id = sqlc.arg(account_id)::uuid;

-- name: InsertSecretGroup :one
INSERT INTO secret_groups (account_id, name, created_by)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(name)::text, sqlc.narg(created_by)::uuid)
ON CONFLICT (account_id, name) DO NOTHING
RETURNING id, account_id, name, created_by, created_at, updated_at;

-- name: GetSecretGroup :one
SELECT g.id, g.account_id, g.name, g.created_by, g.created_at, g.updated_at,
    (SELECT count(*) FROM secret_group_values v WHERE v.group_id = g.id)::bigint AS key_count
FROM secret_groups g
WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.name = sqlc.arg(name)::text;

-- name: LockSecretGroup :one
-- Serializes writers of one group's value set so the key count limit holds.
SELECT id FROM secret_groups
WHERE account_id = sqlc.arg(account_id)::uuid AND name = sqlc.arg(name)::text
FOR UPDATE;

-- name: ListSecretGroups :many
SELECT g.id, g.account_id, g.name, g.created_by, g.created_at, g.updated_at,
    (SELECT count(*) FROM secret_group_values v WHERE v.group_id = g.id)::bigint AS key_count
FROM secret_groups g
WHERE g.account_id = sqlc.arg(account_id)::uuid
ORDER BY g.name;

-- name: DeleteSecretGroup :execrows
DELETE FROM secret_groups WHERE account_id = sqlc.arg(account_id)::uuid AND name = sqlc.arg(name)::text;

-- name: CountSecretGroupValues :one
-- The group's key count and whether the written key is already one of them.
SELECT count(*)::bigint AS keys, coalesce(bool_or(key = sqlc.arg(key)::text), false)::bool AS exists
FROM secret_group_values WHERE group_id = sqlc.arg(group_id)::uuid;

-- name: UpsertSecretGroupValue :one
INSERT INTO secret_group_values (group_id, account_id, key, ciphertext, kid, value_hash)
VALUES (sqlc.arg(group_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(key)::text,
        sqlc.arg(ciphertext)::bytea, sqlc.arg(kid)::text, sqlc.arg(value_hash)::text)
ON CONFLICT (group_id, key) DO UPDATE
    SET ciphertext = excluded.ciphertext, kid = excluded.kid, value_hash = excluded.value_hash,
        secret_version = secret_group_values.secret_version + 1, updated_at = now()
    WHERE secret_group_values.account_id = excluded.account_id
RETURNING key, kid, value_hash, secret_version, created_at, updated_at;

-- name: TouchSecretGroup :exec
UPDATE secret_groups SET updated_at = now() WHERE id = sqlc.arg(id)::uuid;

-- name: DeleteSecretGroupValue :execrows
DELETE FROM secret_group_values
WHERE group_id = sqlc.arg(group_id)::uuid AND account_id = sqlc.arg(account_id)::uuid AND key = sqlc.arg(key)::text;

-- name: ListSecretGroupValues :many
-- Metadata only: listings never carry ciphertext.
SELECT key, kid, value_hash, secret_version, created_at, updated_at,
    coalesce(value_changed_at, updated_at)::timestamptz AS value_changed_at
FROM secret_group_values
WHERE group_id = sqlc.arg(group_id)::uuid AND account_id = sqlc.arg(account_id)::uuid
ORDER BY key;

-- name: CompareAndSwapSecretGroupEnvelope :execrows
UPDATE secret_group_values g SET kid = sqlc.arg(replacement)::jsonb#>>'{0,kid}',
 ciphertext = decode(sqlc.arg(replacement)::jsonb#>>'{0,ciphertext}', 'base64')
WHERE g.account_id = split_part(sqlc.arg(document_id)::text, '/', 1)::uuid
 AND g.group_id = split_part(sqlc.arg(document_id)::text, '/', 2)::uuid
 AND g.key = split_part(sqlc.arg(document_id)::text, '/', 3)
 AND release_secret_group_document(g) = sqlc.arg(previous)::jsonb;

-- name: CountSecretGroupLinks :one
-- A link to a deleted app reaches nothing: it neither blocks deleting the
-- group nor uses up the link limit, and purging the app removes it.
SELECT count(*)::bigint FROM secret_group_links l
LEFT JOIN apps a ON a.id = l.app_id
WHERE l.group_id = sqlc.arg(group_id)::uuid AND (l.target_kind <> 'app' OR a.status <> 'deleted');

-- name: SecretGroupEnvironmentTarget :one
-- A link target lives in the group's namespace, and an organization's group
-- reaches only that organization's resources while a personal group reaches
-- only resources with no organization or a personal one.
SELECT e.id FROM project_environments e
JOIN projects p ON p.id = e.project_id AND p.account_id = e.account_id
WHERE p.id = sqlc.arg(project_id)::uuid AND p.account_id = sqlc.arg(account_id)::uuid
  AND e.slug = sqlc.arg(environment_slug)::text
  AND CASE WHEN EXISTS (SELECT 1 FROM orgs o WHERE o.id = p.account_id AND NOT o.personal_org)
      THEN p.org_id IS NOT DISTINCT FROM p.account_id
      ELSE p.org_id IS NULL OR EXISTS (SELECT 1 FROM orgs o WHERE o.id = p.org_id AND o.personal_org) END
FOR SHARE OF e;

-- name: SecretGroupAppTarget :one
SELECT a.id FROM apps a
WHERE a.id = sqlc.arg(app_id)::uuid AND a.account_id = sqlc.arg(account_id)::uuid AND a.status <> 'deleted'
  AND CASE WHEN EXISTS (SELECT 1 FROM orgs o WHERE o.id = a.account_id AND NOT o.personal_org)
      THEN a.org_id IS NOT DISTINCT FROM a.account_id
      ELSE a.org_id IS NULL OR EXISTS (SELECT 1 FROM orgs o WHERE o.id = a.org_id AND o.personal_org) END;

-- name: SecretGroupLinkConflict :many
-- A key the group shares with another group already linked to the target.
SELECT v.key, og.name AS other_group
FROM secret_group_values v
JOIN secret_group_values ov ON ov.key = v.key AND ov.group_id <> v.group_id
JOIN secret_group_links ol ON ol.group_id = ov.group_id AND ol.target_kind = sqlc.arg(target_kind)::text
    AND ((ol.target_kind = 'environment' AND ol.project_id = sqlc.narg(project_id)::uuid AND ol.environment_slug = sqlc.narg(environment_slug)::text)
      OR (ol.target_kind = 'app' AND ol.app_id = sqlc.narg(app_id)::uuid AND ol.scope = sqlc.narg(scope)::text))
JOIN secret_groups og ON og.id = ov.group_id
WHERE v.group_id = sqlc.arg(group_id)::uuid
ORDER BY v.key, og.name
LIMIT 1;

-- name: SecretGroupKeyConflict :many
-- Another group that provides key to a target this group is linked to.
SELECT og.name AS other_group
FROM secret_group_links l
JOIN secret_group_links ol ON ol.group_id <> l.group_id AND ol.target_kind = l.target_kind
    AND ((l.target_kind = 'environment' AND ol.project_id = l.project_id AND ol.environment_slug = l.environment_slug)
      OR (l.target_kind = 'app' AND ol.app_id = l.app_id AND ol.scope = l.scope))
JOIN secret_group_values ov ON ov.group_id = ol.group_id AND ov.key = sqlc.arg(key)::text
JOIN secret_groups og ON og.id = ol.group_id
WHERE l.group_id = sqlc.arg(group_id)::uuid
ORDER BY og.name
LIMIT 1;

-- name: InsertSecretGroupLink :one
INSERT INTO secret_group_links (group_id, account_id, target_kind, project_id, environment_slug, app_id, scope, created_by)
VALUES (sqlc.arg(group_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(target_kind)::text, sqlc.narg(project_id)::uuid,
        sqlc.narg(environment_slug)::text, sqlc.narg(app_id)::uuid, sqlc.narg(scope)::text, sqlc.narg(created_by)::uuid)
ON CONFLICT DO NOTHING
RETURNING id, created_at;

-- name: DeleteSecretGroupLink :execrows
DELETE FROM secret_group_links
WHERE group_id = sqlc.arg(group_id)::uuid AND account_id = sqlc.arg(account_id)::uuid AND target_kind = sqlc.arg(target_kind)::text
  AND ((target_kind = 'environment' AND project_id = sqlc.narg(project_id)::uuid AND environment_slug = sqlc.narg(environment_slug)::text)
    OR (target_kind = 'app' AND app_id = sqlc.narg(app_id)::uuid AND scope = sqlc.narg(scope)::text));

-- name: ListSecretGroupLinks :many
SELECT l.id, l.target_kind, l.project_id, coalesce(p.slug, '')::text AS project_slug, l.environment_slug,
    l.app_id, coalesce(a.slug, '')::text AS app_slug, l.scope, l.created_by, l.created_at
FROM secret_group_links l
LEFT JOIN projects p ON p.id = l.project_id
LEFT JOIN apps a ON a.id = l.app_id
WHERE l.group_id = sqlc.arg(group_id)::uuid AND l.account_id = sqlc.arg(account_id)::uuid
  AND (l.target_kind <> 'app' OR a.status <> 'deleted')
ORDER BY l.target_kind, project_slug, l.environment_slug, app_slug, l.scope;

-- name: LinkedSecretGroupValues :many
-- Metadata of the group values linked to a project environment and to an app
-- scope, without ciphertext.
SELECT l.target_kind AS layer, g.name AS group_name, v.key, v.secret_version, v.value_hash
FROM secret_group_links l
JOIN secret_groups g ON g.id = l.group_id AND g.account_id = l.account_id
JOIN secret_group_values v ON v.group_id = g.id AND v.account_id = l.account_id
WHERE l.account_id = sqlc.arg(account_id)::uuid AND (
    (l.target_kind = 'environment' AND l.project_id = sqlc.narg(project_id)::uuid AND l.environment_slug = sqlc.narg(environment_slug)::text)
    OR (l.target_kind = 'app' AND l.app_id = sqlc.narg(app_id)::uuid AND l.scope = sqlc.narg(scope)::text))
ORDER BY l.target_kind, v.key, g.name;

-- name: SecretGroupReach :many
-- The app scopes a group reaches and their booted instances; stale counts
-- instances that booted before what they should hold last changed: a group
-- value set, a key unset (its retained 'delete' version), or the link that
-- reaches the scope. They keep the older set until they boot again. The
-- group's updated_at advances on every value write, so an unset still counts
-- after its retained version is purged. overridden_keys are the group's keys
-- the app scope sets itself: its own value wins, so a rotation never reaches
-- it there (prod hunt r106). default and production are one environment.
WITH g AS (
    SELECT id, updated_at FROM secret_groups WHERE account_id = sqlc.arg(account_id)::uuid AND name = sqlc.arg(name)::text
), latest AS (
    SELECT greatest(
        (SELECT updated_at FROM g),
        (SELECT max(v.updated_at) FROM secret_group_values v WHERE v.group_id = (SELECT id FROM g)),
        (SELECT max(h.replaced_at) FROM secret_group_value_versions h
          WHERE h.group_id = (SELECT id FROM g) AND h.replaced_by = 'delete')) AS at
), links AS (
    SELECT a.id AS app_id, a.slug, s.scope, l.created_at
    FROM secret_group_links l JOIN apps a ON a.id = l.app_id AND a.status <> 'deleted'
    CROSS JOIN LATERAL unnest(CASE WHEN l.scope = 'default' THEN ARRAY['default', 'production']
        ELSE ARRAY[l.scope] END) AS s(scope)
    WHERE l.group_id = (SELECT id FROM g) AND l.target_kind = 'app'
    UNION ALL
    SELECT a.id, a.slug, s.scope, l.created_at
    FROM secret_group_links l
    JOIN apps a ON a.project_id = l.project_id AND a.account_id = l.account_id AND a.status <> 'deleted'
        AND coalesce(a.preview_of_slug, '') = ''
    CROSS JOIN LATERAL unnest(CASE WHEN l.environment_slug = 'production' THEN ARRAY['default', 'production']
        ELSE ARRAY[l.environment_slug] END) AS s(scope)
    WHERE l.group_id = (SELECT id FROM g) AND l.target_kind = 'environment'
), reached AS (
    SELECT links.app_id, links.slug, links.scope,
        greatest(max(links.created_at), (SELECT at FROM latest)) AS changed_at
    FROM links GROUP BY links.app_id, links.slug, links.scope
)
SELECT r.app_id, r.slug::text AS app_slug, r.scope::text AS scope,
    count(i.id)::bigint AS booted,
    count(i.id) FILTER (WHERE i.started_at < r.changed_at)::bigint AS stale,
    coalesce((SELECT array_agg(v.key ORDER BY v.key) FROM secret_group_values v
        WHERE v.group_id = (SELECT id FROM g)
          AND (EXISTS (SELECT 1 FROM app_secrets s WHERE s.app_id = r.app_id AND s.key = v.key
                AND (s.scope = r.scope OR (s.scope IN ('default', 'production') AND r.scope IN ('default', 'production'))))
            OR EXISTS (SELECT 1 FROM app_envs e WHERE e.app_id = r.app_id AND e.key = v.key
                AND (e.scope = r.scope OR (e.scope IN ('default', 'production') AND r.scope IN ('default', 'production')))))),
        '{}')::text[] AS overridden_keys
FROM reached r
LEFT JOIN deployments d ON d.app_id = r.app_id AND coalesce(nullif(d.scope, ''), 'default') = r.scope
LEFT JOIN instances i ON i.deployment_id = d.id AND i.state IN ('running', 'warm', 'frozen')
GROUP BY r.app_id, r.slug, r.scope
HAVING count(i.id) > 0 OR r.scope <> 'production'
ORDER BY r.slug, r.scope;

-- name: ListSecretGroupValueVersions :many
-- Retained previous sealed values of one key, newest first.
SELECT v.id, v.key, v.ciphertext, v.kid, v.value_hash, v.secret_version, v.replaced_by, v.replaced_at
FROM secret_group_value_versions v
JOIN secret_groups g ON g.id = v.group_id
WHERE g.account_id = sqlc.arg(account_id)::uuid AND g.name = sqlc.arg(name)::text AND v.key = sqlc.arg(key)::text
  AND v.replaced_at > clock_timestamp() - interval '30 days'
ORDER BY v.id DESC;

-- name: PurgeSecretGroupValueVersions :execrows
DELETE FROM secret_group_value_versions v USING secret_groups g
WHERE g.id = v.group_id AND g.account_id = sqlc.arg(account_id)::uuid AND g.name = sqlc.arg(name)::text
  AND v.key = sqlc.arg(key)::text;

-- name: SweepSecretGroupValueVersions :execrows
DELETE FROM secret_group_value_versions WHERE id IN (
  SELECT id FROM secret_group_value_versions WHERE replaced_at < sqlc.arg(before)::timestamptz LIMIT 1000);

-- name: ReadProjectEnvironmentCloneSecretGroupLinks :many
-- An environment clone links the stage to the groups linked to its source
-- (ADR-20261130214124 amendment 1).
SELECT l.group_id FROM secret_group_links l
WHERE l.account_id = sqlc.arg(account_id)::uuid AND l.target_kind = 'environment'
  AND l.project_id = sqlc.arg(project_id)::uuid AND l.environment_slug = sqlc.arg(environment_slug)::text
ORDER BY l.group_id;

-- name: InsertProjectEnvironmentCloneSecretGroupLink :execrows
-- Links a clone's target environment to one captured group, if the group
-- still exists in the account.
INSERT INTO secret_group_links (group_id, account_id, target_kind, project_id, environment_slug)
SELECT g.id, g.account_id, 'environment', sqlc.arg(project_id)::uuid, sqlc.arg(environment_slug)::text
FROM secret_groups g
WHERE g.id = sqlc.arg(group_id)::uuid AND g.account_id = sqlc.arg(account_id)::uuid
ON CONFLICT DO NOTHING;

-- name: CopyProjectEnvironmentSecretGroupLinks :execrows
-- A clone without a checkpoint links the stage to its source's groups, as it
-- copies the source's shared secrets.
INSERT INTO secret_group_links (group_id, account_id, target_kind, project_id, environment_slug)
SELECT l.group_id, l.account_id, 'environment', l.project_id, sqlc.arg(target_slug)::text
FROM secret_group_links l
WHERE l.account_id = sqlc.arg(account_id)::uuid AND l.target_kind = 'environment'
  AND l.project_id = sqlc.arg(project_id)::uuid AND l.environment_slug = sqlc.arg(source_slug)::text
ON CONFLICT DO NOTHING;
-- name: ReadSecretGroupReleasePresence :one
-- Current key names describe a boundary only when it follows the latest
-- reachability change for both the environment and the captured app lane.
SELECT greatest(h.group_presence_recording_started_at, e.created_at, a.created_at,
                e.secret_group_presence_changed_at, scope.secret_group_presence_changed_at)::timestamptz AS known_from,
       ARRAY(
           SELECT DISTINCT v.key FROM secret_group_links l
           JOIN secret_groups g ON g.id = l.group_id AND g.account_id = e.account_id
           JOIN secret_group_values v ON v.group_id = g.id AND v.account_id = e.account_id
           WHERE l.account_id = e.account_id AND (
               (l.target_kind = 'environment' AND l.project_id = e.project_id AND l.environment_slug = e.slug)
               OR (l.target_kind = 'app' AND l.app_id = a.id AND l.scope = sqlc.arg(scope)::text))
       )::text[] AS keys
FROM project_environments e
JOIN apps a ON a.account_id = e.account_id AND a.project_id = e.project_id AND a.id = sqlc.arg(app_id)::uuid
CROSS JOIN project_environment_secret_history_state h
LEFT JOIN app_runtime_config_scope_changes scope ON scope.app_id = a.id AND scope.scope = sqlc.arg(scope)::text
WHERE e.id = sqlc.arg(environment_id)::uuid AND e.account_id = sqlc.arg(account_id)::uuid
  AND e.project_id = sqlc.arg(project_id)::uuid AND h.singleton AND h.group_presence_recording_started_at IS NOT NULL
  AND a.status <> 'deleted' AND a.deleted_at IS NULL AND coalesce(a.preview_of_slug, '') = '';
