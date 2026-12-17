-- name: ReadBackfill :one
SELECT p.api_base, a.slug, p.source_bucket_id::text AS source_bucket, p.target_bucket_id::text AS target_bucket, p.prefix,
       coalesce(b.key_marker,'')::text AS key_marker, coalesce(b.version_marker,'')::text AS version_marker,
       coalesce(b.pages,0)::bigint AS pages, (b.completed_at IS NOT NULL)::boolean AS done,
       EXISTS (
           SELECT 1 FROM object_replication_backfill_items i
           WHERE i.policy_id=p.id AND i.source_version_id=NULLIF(NULLIF(b.version_marker,''),'null')::uuid
       )::boolean AS boundary_tracked
FROM object_replication_policies p
JOIN apps a ON a.id=p.app_id AND a.account_id=p.account_id AND a.status<>'deleted'
JOIN object_buckets src ON src.id=p.source_bucket_id AND src.account_id=p.account_id AND src.app_id=p.app_id
JOIN object_buckets dst ON dst.id=p.target_bucket_id AND dst.account_id=p.account_id AND dst.app_id=p.app_id
JOIN object_bucket_versioning sv ON sv.bucket_id=src.id
JOIN object_bucket_versioning dv ON dv.bucket_id=dst.id
LEFT JOIN object_replication_backfills b ON b.policy_id=p.id
WHERE p.id=sqlc.arg(policy_id)::text::uuid AND src.scope=dst.scope AND src.backend_id<>dst.backend_id
  AND src.state='ready' AND dst.state='ready' AND NOT dst.public_read
  AND src.backend_fingerprint=p.source_fingerprint AND dst.backend_fingerprint=p.target_fingerprint
  AND sv.state='ready' AND dv.state='ready' AND sv.observed_status='Enabled' AND dv.observed_status='Enabled';

-- name: LockBackfillPolicy :one
SELECT true FROM object_replication_policies
WHERE id=sqlc.arg(policy_id)::text::uuid FOR KEY SHARE;

-- name: StartBackfill :exec
INSERT INTO object_replication_backfills (policy_id)
VALUES (sqlc.arg(policy_id)::text::uuid) ON CONFLICT DO NOTHING;

-- name: CheckpointBackfill :execrows
UPDATE object_replication_backfills
SET key_marker=sqlc.arg(key_marker), version_marker=sqlc.arg(version_marker), pages=pages+1,
    versions_scanned=versions_scanned+sqlc.arg(scanned)::bigint,
    current_null_skipped=current_null_skipped+sqlc.arg(nulls_skipped)::bigint,
    current_delete_markers_skipped=current_delete_markers_skipped+sqlc.arg(markers_skipped)::bigint,
    completed_at=CASE WHEN sqlc.arg(key_marker)='' THEN now() END
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND pages=sqlc.arg(expected_pages) AND completed_at IS NULL;

-- name: RecordBackfillBoundary :execrows
INSERT INTO object_replication_backfill_boundaries (policy_id,key_marker,version_marker)
VALUES (sqlc.arg(policy_id)::text::uuid,sqlc.arg(key_marker),sqlc.arg(version_marker)) ON CONFLICT DO NOTHING;

-- name: AdmitBackfillItems :exec
INSERT INTO object_replication_work (policy_id,event_id,object_key,source_version_id,source_etag,size_bytes)
SELECT sqlc.arg(policy_id)::text::uuid,'backfill:'||source_version_id::text,object_key,source_version_id,source_etag,size_bytes
FROM jsonb_to_recordset(sqlc.arg(candidates)::jsonb) AS c(
    object_key text, source_version_id uuid, source_etag text, size_bytes bigint)
ON CONFLICT (policy_id,source_version_id) DO NOTHING;

-- name: TrackBackfillItems :one
WITH matches AS (
    SELECT w.policy_id,w.source_version_id
    FROM jsonb_to_recordset(sqlc.arg(candidates)::jsonb) AS c(
        object_key text, source_version_id uuid, source_etag text, size_bytes bigint)
    JOIN object_replication_work w ON w.policy_id=sqlc.arg(policy_id)::text::uuid AND w.source_version_id=c.source_version_id
        AND w.object_key=c.object_key AND w.source_etag=c.source_etag AND w.size_bytes=c.size_bytes
), tracked AS (
    INSERT INTO object_replication_backfill_items (policy_id,source_version_id)
    SELECT policy_id,source_version_id FROM matches ON CONFLICT DO NOTHING
)
SELECT count(*) FROM matches;

-- name: GetBackfillStatus :one
SELECT b.pages, b.versions_scanned, b.current_null_skipped, b.current_delete_markers_skipped, b.completed_at,
       count(*) FILTER (WHERE w.state='pending') AS pending, count(*) FILTER (WHERE w.state='blocked') AS blocked,
       count(*) FILTER (WHERE w.state='completed') AS completed, count(*) FILTER (WHERE w.state='superseded') AS superseded
FROM object_replication_backfills b
LEFT JOIN object_replication_backfill_items i ON i.policy_id=b.policy_id
LEFT JOIN object_replication_work w ON w.policy_id=i.policy_id AND w.source_version_id=i.source_version_id
WHERE b.policy_id=sqlc.arg(policy_id)::text::uuid GROUP BY b.policy_id;
