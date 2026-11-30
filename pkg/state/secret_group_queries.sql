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
SELECT key, kid, value_hash, secret_version, created_at, updated_at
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
