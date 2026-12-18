-- ADR-20261218233807 §1: agent context packages. Every write of one account
-- runs under LockAccount, so package counts, version numbers, stored bytes
-- and pruning cannot race.

-- name: LockAccount :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent_contexts:' || sqlc.arg(account_key)::text, 0));

-- name: CountPackages :one
SELECT count(*)::int FROM agent_context_packages WHERE account_id = @account_id;

-- name: PackageByName :one
SELECT * FROM agent_context_packages WHERE account_id = @account_id AND name = @name;

-- name: PackageByID :one
SELECT * FROM agent_context_packages WHERE account_id = @account_id AND id = @id;

-- name: ListPackages :many
SELECT p.*,
       (SELECT count(*) FROM agent_context_package_versions v WHERE v.package_id = p.id)::int AS version_count,
       (SELECT max(v.version) FROM agent_context_package_versions v WHERE v.package_id = p.id)::int AS latest_version
FROM agent_context_packages p
WHERE p.account_id = @account_id
ORDER BY p.name;

-- name: InsertPackage :one
INSERT INTO agent_context_packages (account_id, name, description)
VALUES (@account_id, @name, @description)
RETURNING *;

-- name: UpdatePackage :one
UPDATE agent_context_packages
SET description = @description,
    next_version = @next_version,
    live_version = sqlc.narg('live_version'),
    previous_live_version = sqlc.narg('previous_live_version'),
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: DeletePackage :exec
DELETE FROM agent_context_packages WHERE id = @id;

-- name: LatestVersion :one
SELECT * FROM agent_context_package_versions WHERE package_id = @package_id ORDER BY version DESC LIMIT 1;

-- name: GetVersion :one
SELECT * FROM agent_context_package_versions WHERE package_id = @package_id AND version = @version;

-- name: ListVersions :many
SELECT * FROM agent_context_package_versions WHERE package_id = @package_id ORDER BY version DESC;

-- name: InsertVersion :exec
INSERT INTO agent_context_package_versions
  (package_id, version, account_id, digest, manifest, warnings, file_count, total_bytes, total_tokens, note)
VALUES (@package_id, @version, @account_id, @digest, @manifest, @warnings, @file_count, @total_bytes, @total_tokens, @note);

-- name: InsertVersionFiles :exec
-- Set-returning functions in one SELECT list advance together, so the
-- arrays (of equal length) zip into rows.
INSERT INTO agent_context_version_files (package_id, version, account_id, path, sha256, size, tokens, title, description)
SELECT @package_id::uuid, @version::int, @account_id::uuid,
       unnest(@paths::text[]), unnest(@shas::text[]), unnest(@sizes::int[]),
       unnest(@tokens::int[]), unnest(@titles::text[]), unnest(@descriptions::text[]);

-- name: VersionFiles :many
SELECT path, sha256, size, tokens, title, description
FROM agent_context_version_files
WHERE package_id = @package_id AND version = @version
ORDER BY path;

-- name: PrunableVersions :many
-- Versions past the newest @keep that are neither live nor previous live.
SELECT v.version FROM agent_context_package_versions v
JOIN agent_context_packages p ON p.id = v.package_id
WHERE v.package_id = @package_id
  AND v.version IS DISTINCT FROM p.live_version
  AND v.version IS DISTINCT FROM p.previous_live_version
  AND v.version NOT IN (SELECT k.version FROM agent_context_package_versions k
                        WHERE k.package_id = @package_id ORDER BY k.version DESC LIMIT @keep)
ORDER BY v.version;

-- name: VersionShas :many
SELECT DISTINCT sha256 FROM agent_context_version_files WHERE package_id = @package_id AND version = @version;

-- name: PackageShas :many
SELECT DISTINCT sha256 FROM agent_context_version_files WHERE package_id = @package_id;

-- name: DeleteVersion :exec
DELETE FROM agent_context_package_versions WHERE package_id = @package_id AND version = @version;

-- name: ExistingBlobs :many
SELECT sha256 FROM agent_context_blobs WHERE account_id = @account_id AND sha256 = ANY(@shas::text[]);

-- name: InsertBlob :exec
INSERT INTO agent_context_blobs (account_id, sha256, body, size)
VALUES (@account_id, @sha256, @body, octet_length(@body::bytea))
ON CONFLICT (account_id, sha256) DO NOTHING;

-- name: StoredBytes :one
SELECT coalesce(sum(size), 0)::bigint FROM agent_context_blobs WHERE account_id = @account_id;

-- name: DeleteUnreferencedBlobs :exec
DELETE FROM agent_context_blobs b
WHERE b.account_id = @account_id AND b.sha256 = ANY(@shas::text[])
  AND NOT EXISTS (SELECT 1 FROM agent_context_version_files f WHERE f.account_id = b.account_id AND f.sha256 = b.sha256);

-- name: GetBlob :one
SELECT body FROM agent_context_blobs WHERE account_id = @account_id AND sha256 = @sha256;

-- name: GetBlobs :many
SELECT sha256, body FROM agent_context_blobs WHERE account_id = @account_id AND sha256 = ANY(@shas::text[]);

-- name: UpsertResolution :one
INSERT INTO agent_context_resolutions (account_id, digest, root_package_id, root_version, body)
VALUES (@account_id, @digest, @root_package_id, @root_version, @body)
ON CONFLICT (account_id, digest) DO UPDATE SET created_at = now()
RETURNING id, created_at;

-- name: GetResolution :one
SELECT * FROM agent_context_resolutions WHERE account_id = @account_id AND id = @id;
