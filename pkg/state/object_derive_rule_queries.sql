-- Derive rules of public buckets (ADR-20261207225454). The edge reads them
-- through pgCore (EdgeStore); apid replaces them.

-- name: ListObjectDeriveRules :many
SELECT id::text AS id, account_id::text AS account_id, app_id::text AS app_id, bucket_id::text AS bucket_id,
       name, pattern, route, source, allowed_values, max_bytes, managed_by, enabled, created_at, updated_at
  FROM object_derive_rules
 WHERE account_id = sqlc.arg(account_id)::uuid
   AND app_id = sqlc.arg(app_id)::uuid
   AND bucket_id = sqlc.arg(bucket_id)::uuid
 ORDER BY name;

-- name: LockObjectBucketForDeriveRules :one
-- The bucket row serializes replacements of one bucket's rules.
SELECT id::text AS id
  FROM object_buckets
 WHERE id = sqlc.arg(bucket_id)::uuid
   AND account_id = sqlc.arg(account_id)::uuid
   AND app_id = sqlc.arg(app_id)::uuid
   FOR UPDATE;

-- name: UpsertObjectDeriveRule :exec
-- A replaced rule keeps its ID and creation time. (Renders are receipted
-- under the rule's name, so purge does not depend on the ID.)
INSERT INTO object_derive_rules
  (id, account_id, app_id, bucket_id, name, pattern, route, source, allowed_values, max_bytes, managed_by, enabled)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(app_id)::uuid, sqlc.arg(bucket_id)::uuid,
        sqlc.arg(name), sqlc.arg(pattern), sqlc.arg(route), sqlc.arg(source), sqlc.arg(allowed_values)::jsonb,
        sqlc.arg(max_bytes), sqlc.arg(managed_by), sqlc.arg(enabled))
ON CONFLICT (id) DO UPDATE SET pattern = EXCLUDED.pattern, route = EXCLUDED.route, source = EXCLUDED.source,
  allowed_values = EXCLUDED.allowed_values, max_bytes = EXCLUDED.max_bytes, enabled = EXCLUDED.enabled, updated_at = now();

-- name: DeleteObjectDeriveRulesNotKept :exec
-- Drops one owner's rules that a replacement did not keep.
DELETE FROM object_derive_rules
 WHERE bucket_id = sqlc.arg(bucket_id)::uuid
   AND managed_by = sqlc.arg(managed_by)
   AND NOT (id = ANY(sqlc.arg(keep)::uuid[]));

-- name: DeleteObjectDeriveRule :execrows
DELETE FROM object_derive_rules
 WHERE account_id = sqlc.arg(account_id)::uuid
   AND app_id = sqlc.arg(app_id)::uuid
   AND bucket_id = sqlc.arg(bucket_id)::uuid
   AND name = sqlc.arg(name);

-- name: ListObjectDeriveReceipts :many
-- Keys a rule's renders still own, in key order after a cursor: the latest
-- completed tracked write of the key is the rule's render, and no completed
-- deletion of the key came after it. A key the customer overwrote, or one
-- already purged, is not listed, so a purge resumes past what it deleted.
SELECT k.object_key, k.etag
  FROM (
    SELECT c.object_key, c.subject_id, c.etag, c.created_at,
           row_number() OVER (PARTITION BY c.object_key ORDER BY c.created_at DESC, c.id DESC) AS newest
      FROM object_upload_completions c
     WHERE c.bucket_id = sqlc.arg(bucket_id)::uuid
       AND c.status = 'completed'
       AND c.write_phase <> 'untracked'
       AND c.object_key > sqlc.arg(after_key)::text
       AND c.object_key IN (
         SELECT r.object_key
           FROM object_upload_completions r
          WHERE r.bucket_id = sqlc.arg(bucket_id)::uuid
            AND r.account_id = sqlc.arg(account_id)::uuid
            AND r.subject_id = sqlc.arg(subject_id)
            AND r.status = 'completed'
            AND r.write_phase <> 'untracked'
            AND r.object_key > sqlc.arg(after_key)::text)
  ) k
  LEFT JOIN (
    SELECT d.object_key, max(d.created_at) AS deleted_at
      FROM object_deletions d
     WHERE d.bucket_id = sqlc.arg(bucket_id)::uuid
       AND d.state = 'completed'
       AND d.object_key > sqlc.arg(after_key)::text
     GROUP BY d.object_key
  ) gone ON gone.object_key = k.object_key
 WHERE k.newest = 1
   AND k.subject_id = sqlc.arg(subject_id)
   AND (gone.deleted_at IS NULL OR gone.deleted_at < k.created_at)
 ORDER BY k.object_key
 LIMIT sqlc.arg(row_limit)::int;

-- name: ListRenderableObjectDeriveRules :many
-- The edge's read: a bucket's rules with its account's plan, which decides
-- whether they may render (a downgrade stops renders at once).
SELECT r.id::text AS id, r.account_id::text AS account_id, r.app_id::text AS app_id, r.bucket_id::text AS bucket_id,
       r.name, r.pattern, r.route, r.source, r.allowed_values, r.max_bytes, r.managed_by, r.enabled, r.created_at, r.updated_at,
       a.plan AS account_plan
  FROM object_derive_rules r
  JOIN accounts a ON a.id = r.account_id
 WHERE r.account_id = sqlc.arg(account_id)::uuid
   AND r.app_id = sqlc.arg(app_id)::uuid
   AND r.bucket_id = sqlc.arg(bucket_id)::uuid
 ORDER BY r.name;
