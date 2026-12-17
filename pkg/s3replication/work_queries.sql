-- name: ClaimReplicationWork :one
WITH next AS (
    SELECT w.id
    FROM object_replication_work w
    WHERE w.policy_id=sqlc.arg(policy_id)::text::uuid AND w.state='pending' AND w.available_at<=now()
      AND NOT EXISTS (
          SELECT 1 FROM object_replication_repairs r
          WHERE r.policy_id=w.policy_id AND r.object_key=w.object_key AND r.state IN ('pending','blocked')
            AND w.upload_id IS NULL AND w.multipart_checkpoint IS NULL AND w.delete_receipt_id IS NULL
            AND NOT (r.state='blocked' AND r.error_code IN ('multipart_unsupported','signed_put_unsupported')
                     AND r.source_version_id<>w.source_version_id AND r.upload_id IS NULL
                     AND r.multipart_checkpoint IS NULL AND r.multipart_corruption_checkpoint IS NULL)
      )
      AND NOT EXISTS (
          SELECT 1 FROM object_replication_work x
          WHERE x.policy_id=w.policy_id AND x.object_key=w.object_key AND x.id<>w.id
            AND (x.state='blocked' AND (x.error_code NOT IN ('pilot_size_limit','multipart_unsupported','signed_put_unsupported') OR x.upload_id IS NOT NULL
                    OR x.multipart_checkpoint IS NOT NULL OR x.delete_receipt_id IS NOT NULL)
                 OR x.state='pending'
                 AND (x.upload_id IS NOT NULL OR x.multipart_checkpoint IS NOT NULL
                      OR x.delete_receipt_id IS NOT NULL
                      OR w.upload_id IS NULL AND w.multipart_checkpoint IS NULL AND w.delete_receipt_id IS NULL AND x.id<w.id))
      )
    ORDER BY w.id LIMIT 1
)
UPDATE object_replication_work w
SET attempts=w.attempts+1
FROM next
WHERE w.id=next.id
RETURNING w.id, w.object_key, w.source_version_id::text AS source_version_id,
          coalesce(w.source_etag,'')::text AS source_etag, w.size_bytes,
          coalesce(w.upload_id::text,'')::text AS upload_id, w.attempts, w.payload_proof, w.multipart_checkpoint,
          (w.source_etag IS NULL)::boolean AS delete_marker, coalesce(w.delete_receipt_id::text,'')::text AS delete_receipt_id,
          w.confirmed_failures, w.error_code, w.retry_streak;

-- name: FinishReplicationWork :execrows
UPDATE object_replication_work
SET state=sqlc.arg(state), error_code=sqlc.arg(error_code),
    available_at=now()+make_interval(secs=>sqlc.arg(retry_seconds)::float8),
    finished_at=CASE WHEN sqlc.arg(state)='pending' THEN NULL ELSE now() END,
    upload_id=CASE WHEN sqlc.arg(clear_attempt)::boolean THEN NULL ELSE upload_id END,
    payload_proof=CASE WHEN sqlc.arg(clear_attempt)::boolean THEN NULL ELSE payload_proof END,
    multipart_checkpoint=CASE WHEN sqlc.arg(clear_attempt)::boolean THEN NULL ELSE multipart_checkpoint END,
    delete_receipt_id=CASE WHEN sqlc.arg(clear_attempt)::boolean THEN NULL ELSE delete_receipt_id END,
    target_version_id=NULLIF(sqlc.arg(target_version)::text,'')::uuid,
    confirmed_failures=confirmed_failures+sqlc.arg(confirmed_failure)::boolean::int,
    retry_streak=sqlc.arg(retry_streak)
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND id=sqlc.arg(id) AND state='pending';

-- name: SupersedeUnsupportedReplicationWork :exec
UPDATE object_replication_work
SET state='superseded',error_code='',finished_at=now()
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND object_key=sqlc.arg(object_key)::text
  AND id<sqlc.arg(replacement_id) AND state='blocked' AND error_code IN ('pilot_size_limit','multipart_unsupported','signed_put_unsupported')
  AND upload_id IS NULL AND multipart_checkpoint IS NULL AND delete_receipt_id IS NULL;

-- name: FindReplicationMultipartAttempt :many
SELECT u.id::text AS upload_id
FROM object_replication_policies p
JOIN object_storage_multipart_uploads u ON u.bucket_id=p.target_bucket_id
  AND u.account_id=p.account_id AND u.app_id=p.app_id
WHERE p.id=sqlc.arg(policy_id)::text::uuid AND u.object_key=sqlc.arg(object_key)::text
  AND u.object_metadata->>'resume_fingerprint'=sqlc.arg(fingerprint)::text
  AND u.state NOT IN ('aborted','expired')
LIMIT 2;

-- name: LockReplicationDeleteAttempt :one
SELECT id FROM object_replication_work
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND id=sqlc.arg(id)
  AND delete_receipt_id=sqlc.arg(receipt_id)::text::uuid AND state='pending'
FOR UPDATE;

-- name: ReplicationDeleteAttemptAdmitted :one
SELECT EXISTS (
    SELECT 1 FROM object_deletions
    WHERE id=sqlc.arg(receipt_id)::text::uuid AND bucket_id=sqlc.arg(bucket_id)::text::uuid
      AND object_key=sqlc.arg(object_key)::text
)::boolean;

-- name: RetryBlockedReplicationWork :execrows
UPDATE object_replication_work
SET state='pending', available_at=now(), finished_at=NULL, error_code='', attempts=0,
    confirmed_failures=0, retry_streak=0
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND id=sqlc.arg(id) AND state='blocked';

-- name: ListRecentReplicationFailures :many
SELECT id, object_key, state, error_code, attempts, confirmed_failures,
       (CASE WHEN state='pending' THEN available_at END)::timestamptz AS next_retry_at
FROM object_replication_work WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND state IN ('pending','blocked')
  AND error_code<>'' ORDER BY (state='blocked') DESC,id DESC LIMIT 20;
