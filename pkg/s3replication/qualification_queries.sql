-- name: QualificationBackends :one
SELECT src.backend_id AS source_backend, src.backend_fingerprint AS source_fingerprint,
       dst.backend_id AS target_backend, dst.backend_fingerprint AS target_fingerprint
FROM object_buckets src
JOIN object_buckets dst ON src.app_id=dst.app_id AND src.account_id=dst.account_id AND src.scope=dst.scope
JOIN apps a ON a.id=src.app_id AND a.account_id=src.account_id AND a.status<>'deleted'
WHERE src.id=sqlc.arg(source_id)::text::uuid AND dst.id=sqlc.arg(target_id)::text::uuid
  AND a.slug=sqlc.arg(app) AND src.backend_id<>dst.backend_id
  AND src.state='ready' AND dst.state='ready' AND NOT src.public_read AND NOT dst.public_read
  AND NOT EXISTS (SELECT 1 FROM object_replication_bucket_roles WHERE bucket_id IN (src.id,dst.id));

-- name: QualificationSourceWrite :one
SELECT status,write_phase,version_id,etag FROM object_upload_completions
WHERE id=sqlc.arg(upload_id)::text::uuid AND bucket_id=sqlc.arg(bucket_id)::text::uuid
  AND object_key=sqlc.arg(object_key) AND bytes=sqlc.arg(size_bytes);

-- name: QualificationWork :one
SELECT state,error_code,coalesce(target_version_id::text,'')::text AS target_version,
       coalesce(upload_id::text,'')::text AS upload,
       coalesce(delete_receipt_id::text,'')::text AS delete_receipt,enqueued_at,finished_at
FROM object_replication_work WHERE policy_id=sqlc.arg(policy_id)::text::uuid
  AND object_key=sqlc.arg(object_key) AND source_version_id=sqlc.arg(source_version)::text::uuid;

-- name: QualificationEnrolledBackends :one
SELECT src.backend_id AS source_backend,p.source_fingerprint,
       dst.backend_id AS target_backend,p.target_fingerprint
FROM object_replication_policies p
JOIN object_buckets src ON src.id=p.source_bucket_id AND src.backend_fingerprint=p.source_fingerprint
JOIN object_buckets dst ON dst.id=p.target_bucket_id AND dst.backend_fingerprint=p.target_fingerprint
WHERE p.id=sqlc.arg(policy_id)::text::uuid;
