-- name: ListReplicationRepairFindings :many
SELECT object_key,expected_version_id::text AS expected_version_id,expected_delete_marker
FROM object_replication_audit_findings
WHERE audit_id=sqlc.arg(audit_id)::text::uuid AND code='missing'
  AND object_key>sqlc.arg(after_key)::text
ORDER BY object_key LIMIT sqlc.arg(page_size)::int;

-- name: ReadReplicationRepairCandidate :one
SELECT p.api_base, app.slug, p.source_bucket_id::text AS source_bucket, p.target_bucket_id::text AS target_bucket,
       f.object_key, h.source_version_id::text AS source_version_id, w.source_etag::text AS source_etag,
       w.size_bytes, f.expected_version_id::text AS missing_target_version,
       EXISTS (
           SELECT 1 FROM object_replication_work x
           WHERE x.policy_id=p.id AND x.object_key=f.object_key AND x.state IN ('pending','blocked')
       )::boolean AS key_busy
FROM object_replication_audits a
JOIN object_replication_audit_findings f ON f.audit_id=a.id
JOIN object_replication_policies p ON p.id=a.policy_id
JOIN apps app ON app.id=p.app_id AND app.account_id=p.account_id AND app.status<>'deleted'
JOIN object_buckets src ON src.id=p.source_bucket_id AND src.app_id=p.app_id AND src.account_id=p.account_id
JOIN object_buckets dst ON dst.id=p.target_bucket_id AND dst.app_id=p.app_id AND dst.account_id=p.account_id
JOIN object_bucket_versioning sv ON sv.bucket_id=src.id
JOIN object_bucket_versioning dv ON dv.bucket_id=dst.id
JOIN object_replication_heads h ON h.policy_id=p.id AND h.object_key=f.object_key AND h.target_version_id=f.expected_version_id
JOIN object_replication_work w ON w.policy_id=p.id AND w.source_version_id=h.source_version_id AND w.object_key=h.object_key
WHERE p.id=sqlc.arg(policy_id)::text::uuid AND a.id=sqlc.arg(audit_id)::text::uuid AND f.object_key=sqlc.arg(object_key)::text
  AND a.completed_at IS NOT NULL AND f.code='missing' AND NOT f.expected_delete_marker AND h.target_etag IS NOT NULL
  AND w.state='completed' AND w.source_etag IS NOT NULL
  AND src.state='ready' AND dst.state='ready' AND NOT dst.public_read
  AND src.backend_fingerprint=p.source_fingerprint AND dst.backend_fingerprint=p.target_fingerprint
  AND sv.state='ready' AND dv.state='ready' AND sv.observed_status='Enabled' AND dv.observed_status='Enabled';

-- name: FindReplicationRepair :one
SELECT sqlc.embed(r)
FROM object_replication_audits a
JOIN object_replication_audit_findings f ON f.audit_id=a.id
JOIN object_replication_repairs r ON r.policy_id=a.policy_id AND r.object_key=f.object_key
    AND r.missing_target_version_id=f.expected_version_id
WHERE a.policy_id=sqlc.arg(policy_id)::text::uuid AND a.id=sqlc.arg(audit_id)::text::uuid
  AND f.object_key=sqlc.arg(object_key)::text AND f.code='missing';

-- name: LockReplicationRepairPolicy :one
SELECT true FROM object_replication_policies
WHERE id=sqlc.arg(policy_id)::text::uuid FOR UPDATE;

-- name: InsertReplicationRepair :one
INSERT INTO object_replication_repairs (id,policy_id,audit_id,object_key,source_version_id,source_etag,size_bytes,
    missing_target_version_id,available_at,multipart_size_bytes,multipart_available_at)
VALUES (sqlc.arg(id)::text::uuid,sqlc.arg(policy_id)::text::uuid,sqlc.arg(audit_id)::text::uuid,
    sqlc.arg(object_key),sqlc.arg(source_version_id)::text::uuid,sqlc.arg(source_etag),
    CASE WHEN sqlc.arg(size_bytes)::bigint > 67108864 THEN 0 ELSE sqlc.arg(size_bytes)::bigint END,
    sqlc.arg(missing_target_version_id)::text::uuid,
    CASE WHEN sqlc.arg(size_bytes)::bigint > 67108864 THEN 'infinity'::timestamptz ELSE now() END,
    CASE WHEN sqlc.arg(size_bytes)::bigint > 67108864 THEN sqlc.arg(size_bytes)::bigint END,
    CASE WHEN sqlc.arg(size_bytes)::bigint > 67108864 THEN now() END)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: ClaimReplicationRepair :one
WITH next AS (
    SELECT r.id
    FROM object_replication_repairs r
    WHERE r.policy_id=sqlc.arg(policy_id)::text::uuid AND r.state='pending'
      AND coalesce(r.multipart_corruption_available_at,r.corruption_available_at,r.multipart_available_at,r.available_at)<=now()
      AND NOT EXISTS (
          SELECT 1 FROM object_replication_work w
          WHERE w.policy_id=r.policy_id AND w.object_key=r.object_key AND w.state IN ('pending','blocked')
            AND (w.upload_id IS NOT NULL OR w.multipart_checkpoint IS NOT NULL OR w.delete_receipt_id IS NOT NULL)
      )
    ORDER BY coalesce(r.multipart_corruption_available_at,r.corruption_available_at,r.multipart_available_at,r.available_at),r.id LIMIT 1
)
UPDATE object_replication_repairs r SET attempts=r.attempts+1
FROM next WHERE r.id=next.id
RETURNING r.id::text AS id, r.object_key, r.source_version_id::text AS source_version_id,
    r.source_etag::text AS source_etag, coalesce(r.multipart_corruption_size_bytes,r.multipart_size_bytes,r.size_bytes)::bigint AS size_bytes,
    r.missing_target_version_id::text AS missing_target_version,
    coalesce(r.corruption_sha256,'')::text AS corruption_digest,
    coalesce(r.corruption_target_etag,'')::text AS corruption_target_etag,
    coalesce(r.upload_id::text,'')::text AS upload_id, r.payload_proof,
    coalesce(r.multipart_corruption_checkpoint,r.multipart_checkpoint)::jsonb AS multipart_checkpoint,
    r.attempts, r.confirmed_failures, r.error_code, r.retry_streak;

-- name: SaveReplicationRepairAttempt :execrows
-- Admit a single PUT from either lane after the live limit permits it and no
-- multipart checkpoint remains. Restore ordinary scheduling in the same write.
UPDATE object_replication_repairs r SET upload_id=sqlc.arg(upload_id)::text::uuid,payload_proof=sqlc.arg(proof)::jsonb,
    size_bytes=CASE WHEN sqlc.narg(multipart_checkpoint)::jsonb IS NULL
        THEN coalesce(r.multipart_corruption_size_bytes,r.multipart_size_bytes,r.size_bytes) ELSE r.size_bytes END,
    available_at=CASE WHEN sqlc.narg(multipart_checkpoint)::jsonb IS NULL
        THEN coalesce(r.multipart_available_at,r.available_at) ELSE r.available_at END,
    corruption_available_at=CASE WHEN sqlc.narg(multipart_checkpoint)::jsonb IS NULL
        THEN coalesce(r.multipart_corruption_available_at,r.corruption_available_at) ELSE r.corruption_available_at END,
    multipart_size_bytes=CASE WHEN sqlc.narg(multipart_checkpoint)::jsonb IS NOT NULL THEN r.multipart_size_bytes END,
    multipart_available_at=CASE WHEN sqlc.narg(multipart_checkpoint)::jsonb IS NOT NULL THEN r.multipart_available_at END,
    multipart_corruption_size_bytes=CASE WHEN sqlc.narg(multipart_checkpoint)::jsonb IS NOT NULL THEN r.multipart_corruption_size_bytes END,
    multipart_corruption_available_at=CASE WHEN sqlc.narg(multipart_checkpoint)::jsonb IS NOT NULL THEN r.multipart_corruption_available_at END,
    multipart_checkpoint=CASE WHEN r.multipart_size_bytes IS NOT NULL THEN sqlc.narg(multipart_checkpoint)::jsonb END,
    multipart_corruption_checkpoint=CASE WHEN r.multipart_corruption_size_bytes IS NOT NULL THEN sqlc.narg(multipart_checkpoint)::jsonb END
FROM object_replication_policies p
WHERE r.id=sqlc.arg(id)::text::uuid AND r.policy_id=p.id AND p.id=sqlc.arg(policy_id)::text::uuid AND p.enabled
  AND p.lease_token=sqlc.arg(token)::text::uuid AND p.lease_until>now() AND r.state='pending' AND r.upload_id IS NULL
  AND ((coalesce(r.multipart_corruption_checkpoint,r.multipart_checkpoint) IS NULL) = (sqlc.narg(multipart_checkpoint)::jsonb IS NULL))
  AND (r.scrub_id IS NULL OR r.corruption_sha256=(sqlc.arg(proof)::jsonb->>'sha256'))
  AND EXISTS (
      SELECT 1 FROM object_replication_heads h
      WHERE h.policy_id=r.policy_id AND h.object_key=r.object_key AND h.source_version_id=r.source_version_id
        AND h.target_version_id=r.missing_target_version_id AND h.target_etag IS NOT NULL
        AND (r.scrub_id IS NULL OR h.target_etag=r.corruption_target_etag)
  );

-- name: BindReplicationRepairMultipartGuard :execrows
INSERT INTO object_replication_multipart_guards (upload_id,expected_native_version_id)
SELECT u.id,v.native_version_id
FROM object_replication_repairs r JOIN object_replication_policies p ON p.id=r.policy_id
JOIN object_storage_multipart_uploads u ON u.id=r.upload_id AND u.account_id=p.account_id
    AND u.app_id=p.app_id AND u.bucket_id=p.target_bucket_id AND u.object_key=r.object_key
LEFT JOIN object_version_references v ON r.scrub_id IS NOT NULL AND v.id=r.missing_target_version_id
    AND v.bucket_id=u.bucket_id AND v.object_key=u.object_key AND v.native_version_id<>'null'
WHERE r.id=sqlc.arg(id)::text::uuid AND p.id=sqlc.arg(policy_id)::text::uuid
  AND u.size_bytes=coalesce(r.multipart_corruption_size_bytes,r.multipart_size_bytes) AND u.fixed_admission AND u.part_count>0
  AND u.state='active' AND NOT u.completion_dispatched
  AND (
      (r.scrub_id IS NULL AND u.object_metadata->>'if_none_match'='*' AND coalesce(u.object_metadata->>'if_match','')='')
      OR (r.scrub_id IS NOT NULL AND v.id IS NOT NULL AND coalesce(u.object_metadata->>'if_none_match','')=''
          AND u.object_metadata->>'if_match'=r.corruption_target_etag)
  )
FOR UPDATE OF u
ON CONFLICT DO NOTHING;

-- name: SaveReplicationRepairMultipartProgress :execrows
UPDATE object_replication_repairs r SET
    size_bytes=0, available_at='infinity'::timestamptz,
    multipart_size_bytes=CASE WHEN r.scrub_id IS NULL THEN coalesce(r.multipart_size_bytes,r.size_bytes) END,
    multipart_available_at=CASE WHEN r.scrub_id IS NULL THEN coalesce(r.multipart_available_at,r.available_at) END,
    multipart_checkpoint=CASE WHEN r.scrub_id IS NULL THEN sqlc.arg(checkpoint)::jsonb END,
    corruption_available_at=CASE WHEN r.scrub_id IS NOT NULL THEN 'infinity'::timestamptz END,
    multipart_corruption_size_bytes=CASE WHEN r.scrub_id IS NOT NULL THEN coalesce(r.multipart_corruption_size_bytes,r.size_bytes) END,
    multipart_corruption_available_at=CASE WHEN r.scrub_id IS NOT NULL THEN coalesce(r.multipart_corruption_available_at,r.corruption_available_at) END,
    multipart_corruption_checkpoint=CASE WHEN r.scrub_id IS NOT NULL THEN sqlc.arg(checkpoint)::jsonb END
FROM object_replication_policies p
WHERE r.id=sqlc.arg(id)::text::uuid AND r.policy_id=p.id AND p.id=sqlc.arg(policy_id)::text::uuid AND p.enabled
  AND p.lease_token=sqlc.arg(token)::text::uuid AND p.lease_until>now() AND r.state='pending'
  AND coalesce(r.multipart_corruption_size_bytes,r.multipart_size_bytes,r.size_bytes)>0
  AND r.upload_id IS NOT DISTINCT FROM NULLIF(sqlc.arg(upload_id)::text,'')::uuid
  AND ((coalesce(r.multipart_corruption_checkpoint,r.multipart_checkpoint) IS NULL) = (sqlc.arg(upload_id)::text=''));

-- name: FinishReplicationRepair :execrows
UPDATE object_replication_repairs
SET state=sqlc.arg(state), error_code=sqlc.arg(error_code),
    available_at=CASE WHEN multipart_size_bytes IS NULL AND scrub_id IS NULL THEN now()+make_interval(secs=>sqlc.arg(retry_seconds)::float8)
        ELSE available_at END,
    multipart_available_at=CASE WHEN multipart_size_bytes IS NOT NULL THEN now()+make_interval(secs=>sqlc.arg(retry_seconds)::float8) END,
    corruption_available_at=CASE WHEN scrub_id IS NOT NULL AND multipart_corruption_size_bytes IS NULL
        THEN now()+make_interval(secs=>sqlc.arg(retry_seconds)::float8) ELSE corruption_available_at END,
    multipart_corruption_available_at=CASE WHEN multipart_corruption_available_at IS NOT NULL
        THEN now()+make_interval(secs=>sqlc.arg(retry_seconds)::float8) END,
    finished_at=CASE WHEN sqlc.arg(state)='pending' THEN NULL ELSE now() END,
    upload_id=CASE WHEN sqlc.arg(clear_attempt)::boolean THEN NULL ELSE upload_id END,
    payload_proof=CASE WHEN sqlc.arg(clear_attempt)::boolean THEN NULL ELSE payload_proof END,
    multipart_checkpoint=CASE WHEN sqlc.arg(clear_attempt)::boolean THEN NULL ELSE multipart_checkpoint END,
    multipart_corruption_checkpoint=CASE WHEN sqlc.arg(clear_attempt)::boolean THEN NULL ELSE multipart_corruption_checkpoint END,
    target_version_id=NULLIF(sqlc.arg(target_version)::text,'')::uuid,
    confirmed_failures=confirmed_failures+sqlc.arg(confirmed_failure)::boolean::int,
    retry_streak=sqlc.arg(retry_streak)
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND id=sqlc.arg(id)::text::uuid AND state='pending';

-- name: ReplaceRepairedReplicationHead :execrows
UPDATE object_replication_heads h SET target_version_id=sqlc.arg(target_version)::text::uuid,target_etag=sqlc.arg(target_etag)::text
FROM object_replication_repairs r
WHERE r.id=sqlc.arg(id)::text::uuid AND r.policy_id=sqlc.arg(policy_id)::text::uuid
  AND h.policy_id=r.policy_id AND h.object_key=r.object_key AND h.source_version_id=r.source_version_id
  AND h.target_version_id=r.missing_target_version_id AND h.target_etag IS NOT NULL
  AND (r.scrub_id IS NULL OR h.target_etag=r.corruption_target_etag);

-- name: SupersedeUnsupportedReplicationRepair :exec
UPDATE object_replication_repairs
SET state='superseded',error_code='',finished_at=now()
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND object_key=sqlc.arg(object_key)::text
  AND source_version_id<>sqlc.arg(replacement_version)::text::uuid
  AND state='blocked' AND error_code IN ('multipart_unsupported','signed_put_unsupported') AND upload_id IS NULL
  AND multipart_checkpoint IS NULL AND multipart_corruption_checkpoint IS NULL;

-- name: RetryBlockedReplicationRepair :execrows
UPDATE object_replication_repairs
SET state='pending', available_at=CASE WHEN multipart_size_bytes IS NULL AND scrub_id IS NULL THEN now() ELSE available_at END,
    multipart_available_at=CASE WHEN multipart_size_bytes IS NOT NULL THEN now() END,
    corruption_available_at=CASE WHEN scrub_id IS NOT NULL AND multipart_corruption_size_bytes IS NULL THEN now() ELSE corruption_available_at END,
    multipart_corruption_available_at=CASE WHEN multipart_corruption_available_at IS NOT NULL THEN now() END,
    finished_at=NULL, error_code='', attempts=0,
    confirmed_failures=0, retry_streak=0
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND id=sqlc.arg(id)::text::uuid AND state='blocked';

-- name: ListRecentReplicationRepairs :many
SELECT sqlc.embed(r)
FROM object_replication_repairs r
WHERE r.policy_id=sqlc.arg(policy_id)::text::uuid
ORDER BY (r.state='blocked') DESC,r.enqueued_at DESC,r.id DESC LIMIT 20;

-- name: ListReplicationCorruptionRepairFindings :many
SELECT object_key,target_version_id::text AS target_version_id
FROM object_replication_scrub_findings
WHERE scrub_id=sqlc.arg(scrub_id)::text::uuid AND code='checksum_mismatch'
  AND object_key>sqlc.arg(after_key)::text
ORDER BY object_key LIMIT sqlc.arg(page_size)::int;

-- name: ReadReplicationCorruptionRepairCandidate :one
SELECT p.api_base,app.slug,p.prefix,p.source_bucket_id::text AS source_bucket,p.target_bucket_id::text AS target_bucket,
       f.object_key,h.source_version_id::text AS source_version_id,w.source_etag::text AS source_etag,w.size_bytes,
       f.target_version_id::text AS damaged_target_version,coalesce(h.target_etag,'')::text AS target_etag,
       (EXISTS (
           SELECT 1 FROM object_replication_work x
           WHERE x.policy_id=p.id AND x.object_key=f.object_key AND x.state IN ('pending','blocked')
       ) OR EXISTS (
           SELECT 1 FROM object_replication_repairs x
           WHERE x.policy_id=p.id AND x.object_key=f.object_key AND x.state IN ('pending','blocked')
       ))::boolean AS key_busy
FROM object_replication_scrubs a
JOIN object_replication_scrub_findings f ON f.scrub_id=a.id
JOIN object_replication_policies p ON p.id=a.policy_id
JOIN apps app ON app.id=p.app_id AND app.account_id=p.account_id AND app.status<>'deleted'
JOIN object_buckets src ON src.id=p.source_bucket_id AND src.app_id=p.app_id AND src.account_id=p.account_id
JOIN object_buckets dst ON dst.id=p.target_bucket_id AND dst.app_id=p.app_id AND dst.account_id=p.account_id
JOIN object_bucket_versioning sv ON sv.bucket_id=src.id
JOIN object_bucket_versioning dv ON dv.bucket_id=dst.id
JOIN object_replication_heads h ON h.policy_id=p.id AND h.object_key=f.object_key AND h.target_version_id=f.target_version_id
JOIN object_replication_work w ON w.policy_id=p.id AND w.source_version_id=h.source_version_id AND w.object_key=h.object_key
WHERE p.id=sqlc.arg(policy_id)::text::uuid AND a.id=sqlc.arg(scrub_id)::text::uuid AND f.object_key=sqlc.arg(object_key)::text
  AND a.completed_at IS NOT NULL AND f.code='checksum_mismatch' AND h.target_etag IS NOT NULL
  AND starts_with(f.object_key,p.prefix) AND w.state='completed' AND w.source_etag IS NOT NULL
  AND src.scope=dst.scope AND src.backend_id<>dst.backend_id
  AND src.state='ready' AND dst.state='ready' AND NOT dst.public_read
  AND src.backend_fingerprint=p.source_fingerprint AND dst.backend_fingerprint=p.target_fingerprint
  AND sv.state='ready' AND dv.state='ready' AND sv.observed_status='Enabled' AND dv.observed_status='Enabled';

-- name: FindReplicationCorruptionRepair :one
SELECT sqlc.embed(r)
FROM object_replication_scrubs a
JOIN object_replication_scrub_findings f ON f.scrub_id=a.id
JOIN object_replication_repairs r ON r.policy_id=a.policy_id AND r.object_key=f.object_key
    AND r.missing_target_version_id=f.target_version_id
WHERE a.policy_id=sqlc.arg(policy_id)::text::uuid AND a.id=sqlc.arg(scrub_id)::text::uuid
  AND f.object_key=sqlc.arg(object_key)::text AND a.completed_at IS NOT NULL AND f.code='checksum_mismatch'
  AND r.scrub_id IS NOT NULL;

-- name: InsertReplicationCorruptionRepair :one
INSERT INTO object_replication_repairs (id,policy_id,scrub_id,object_key,source_version_id,source_etag,size_bytes,
    missing_target_version_id,corruption_sha256,corruption_target_etag,available_at,corruption_available_at,
    multipart_corruption_size_bytes,multipart_corruption_available_at,automatic)
VALUES (sqlc.arg(id)::text::uuid,sqlc.arg(policy_id)::text::uuid,sqlc.arg(scrub_id)::text::uuid,
    sqlc.arg(object_key),sqlc.arg(source_version_id)::text::uuid,sqlc.arg(source_etag),
    CASE WHEN sqlc.arg(size_bytes)::bigint > 67108864 THEN 0 ELSE sqlc.arg(size_bytes)::bigint END,
    sqlc.arg(damaged_target_version)::text::uuid,sqlc.arg(sha256)::text,sqlc.arg(target_etag)::text,'infinity'::timestamptz,
    CASE WHEN sqlc.arg(size_bytes)::bigint > 67108864 THEN 'infinity'::timestamptz ELSE now() END,
    CASE WHEN sqlc.arg(size_bytes)::bigint > 67108864 THEN sqlc.arg(size_bytes)::bigint END,
    CASE WHEN sqlc.arg(size_bytes)::bigint > 67108864 THEN now() END,sqlc.arg(automatic)::boolean)
ON CONFLICT DO NOTHING
RETURNING *;

-- name: ConfigureReplicationRepairPreviewSchedule :execrows
INSERT INTO object_replication_repair_preview_schedules (policy_id,enabled,batch_limit,batch_bytes)
SELECT id,sqlc.arg(enabled)::boolean,sqlc.arg(batch_limit)::int,sqlc.arg(batch_bytes)::bigint
FROM object_replication_policies WHERE id=sqlc.arg(policy_id)::text::uuid
ON CONFLICT (policy_id) DO UPDATE
SET enabled=excluded.enabled,
    batch_limit=CASE WHEN excluded.enabled THEN excluded.batch_limit ELSE object_replication_repair_preview_schedules.batch_limit END,
    batch_bytes=CASE WHEN excluded.enabled THEN excluded.batch_bytes ELSE object_replication_repair_preview_schedules.batch_bytes END,
    next_batch_at=now();

-- name: ReadReplicationRepairPreviewSchedule :one
SELECT * FROM object_replication_repair_preview_schedules WHERE policy_id=sqlc.arg(policy_id)::text::uuid;

-- name: ClaimReplicationRepairPreviewSchedule :one
WITH due AS (
    SELECT s.policy_id,latest.id AS scrub_id
    FROM object_replication_repair_preview_schedules s
    JOIN object_replication_policies p ON p.id=s.policy_id
    JOIN LATERAL (
        SELECT id FROM object_replication_scrubs
        WHERE policy_id=s.policy_id AND completed_at IS NOT NULL
        ORDER BY started_at DESC,id DESC LIMIT 1
    ) latest ON true
    WHERE s.policy_id=sqlc.arg(policy_id)::text::uuid AND s.enabled AND p.enabled
      AND s.next_batch_at<=now() AND (s.lease_until IS NULL OR s.lease_until<=now())
      AND (s.scrub_id IS DISTINCT FROM latest.id OR (s.completed_at IS NULL AND s.next_read_bytes<=s.batch_bytes))
    FOR UPDATE OF s SKIP LOCKED
)
UPDATE object_replication_repair_preview_schedules s
SET scrub_id=due.scrub_id,
    cursor=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN '' ELSE s.cursor END,
    outcomes=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN '{}'::jsonb ELSE s.outcomes END,
    reserved_read_bytes=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN 0 ELSE s.reserved_read_bytes END,
    next_read_bytes=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN 0 ELSE s.next_read_bytes END,
    last_batch_failed=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN false ELSE s.last_batch_failed END,
    completed_at=NULL,next_batch_at=now()+interval '1 minute',
    lease_token=sqlc.arg(token)::text::uuid,lease_until=now()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
FROM due WHERE s.policy_id=due.policy_id
RETURNING s.*;

-- name: RenewReplicationRepairPreviewSchedule :execrows
UPDATE object_replication_repair_preview_schedules
SET lease_until=clock_timestamp()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND lease_token=sqlc.arg(token)::text::uuid
  AND lease_until>clock_timestamp();

-- name: FinishReplicationRepairPreviewSchedule :one
UPDATE object_replication_repair_preview_schedules
SET cursor=sqlc.arg(cursor)::text,outcomes=sqlc.arg(outcomes)::jsonb,
    reserved_read_bytes=reserved_read_bytes+sqlc.arg(reserved_read_bytes)::bigint,
    next_read_bytes=sqlc.arg(next_read_bytes)::bigint,last_batch_failed=sqlc.arg(last_batch_failed)::boolean,
    completed_at=CASE WHEN sqlc.arg(done)::boolean THEN now() END,
    lease_token=NULL,lease_until=NULL
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND lease_token=sqlc.arg(token)::text::uuid AND lease_until>now()
RETURNING *;

-- name: ConfigureReplicationAutoRepairSchedule :execrows
INSERT INTO object_replication_auto_repair_schedules (policy_id,enabled,batch_limit,batch_bytes,hourly_limit)
SELECT id,sqlc.arg(enabled)::boolean,sqlc.arg(batch_limit)::int,sqlc.arg(batch_bytes)::bigint,greatest(sqlc.arg(hourly_limit)::int,1)
FROM object_replication_policies WHERE id=sqlc.arg(policy_id)::text::uuid
ON CONFLICT (policy_id) DO UPDATE
SET enabled=excluded.enabled,
    batch_limit=CASE WHEN excluded.enabled THEN excluded.batch_limit ELSE object_replication_auto_repair_schedules.batch_limit END,
    batch_bytes=CASE WHEN excluded.enabled THEN excluded.batch_bytes ELSE object_replication_auto_repair_schedules.batch_bytes END,
    hourly_limit=CASE WHEN excluded.enabled THEN excluded.hourly_limit ELSE object_replication_auto_repair_schedules.hourly_limit END,
    next_batch_at=now(),next_admission_at=CASE WHEN excluded.enabled THEN NULL ELSE object_replication_auto_repair_schedules.next_admission_at END;

-- name: ReadReplicationAutoRepairSchedule :one
SELECT * FROM object_replication_auto_repair_schedules WHERE policy_id=sqlc.arg(policy_id)::text::uuid;

-- name: ClaimReplicationAutoRepairSchedule :one
WITH due AS (
    SELECT s.policy_id,latest.id AS scrub_id
    FROM object_replication_auto_repair_schedules s
    JOIN object_replication_policies p ON p.id=s.policy_id
    JOIN LATERAL (
        SELECT id FROM object_replication_scrubs
        WHERE policy_id=s.policy_id AND completed_at IS NOT NULL
        ORDER BY started_at DESC,id DESC LIMIT 1
    ) latest ON true
    WHERE s.policy_id=sqlc.arg(policy_id)::text::uuid AND s.enabled AND p.enabled
      AND s.next_batch_at<=now() AND (s.lease_until IS NULL OR s.lease_until<=now())
      AND (s.scrub_id IS DISTINCT FROM latest.id OR (
          s.completed_at IS NULL AND s.next_read_bytes<=s.batch_bytes
          AND (s.next_admission_at IS NULL OR s.next_admission_at<=now())
      ))
    FOR UPDATE OF s SKIP LOCKED
)
UPDATE object_replication_auto_repair_schedules s
SET scrub_id=due.scrub_id,
    cursor=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN '' ELSE s.cursor END,
    outcomes=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN '{}'::jsonb ELSE s.outcomes END,
    reserved_read_bytes=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN 0 ELSE s.reserved_read_bytes END,
    next_read_bytes=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN 0 ELSE s.next_read_bytes END,
    next_admission_at=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN NULL ELSE s.next_admission_at END,
    last_batch_failed=CASE WHEN s.scrub_id IS DISTINCT FROM due.scrub_id THEN false ELSE s.last_batch_failed END,
    completed_at=NULL,next_batch_at=now()+interval '1 minute',
    lease_token=sqlc.arg(token)::text::uuid,lease_until=now()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
FROM due WHERE s.policy_id=due.policy_id
RETURNING s.*;

-- name: RenewReplicationAutoRepairSchedule :execrows
UPDATE object_replication_auto_repair_schedules
SET lease_until=clock_timestamp()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND lease_token=sqlc.arg(token)::text::uuid
  AND lease_until>clock_timestamp();

-- name: FinishReplicationAutoRepairSchedule :one
UPDATE object_replication_auto_repair_schedules s
SET cursor=sqlc.arg(cursor)::text,outcomes=sqlc.arg(outcomes)::jsonb,
    reserved_read_bytes=s.reserved_read_bytes+sqlc.arg(reserved_read_bytes)::bigint,
    next_read_bytes=sqlc.arg(next_read_bytes)::bigint,next_admission_at=sqlc.narg(next_admission_at)::timestamptz,
    last_batch_failed=sqlc.arg(last_batch_failed)::boolean,completed_at=CASE WHEN sqlc.arg(done)::boolean THEN now() END,
    lease_token=NULL,lease_until=NULL
FROM object_replication_policies p
WHERE s.policy_id=sqlc.arg(policy_id)::text::uuid AND p.id=s.policy_id
  AND s.lease_token=sqlc.arg(token)::text::uuid AND s.lease_until>now()
RETURNING sqlc.embed(s),p.enabled AS policy_enabled;

-- name: LockAutomaticReplicationRepairAdmission :one
SELECT s.hourly_limit,ARRAY(
    SELECT admitted_at FROM unnest(s.recent_admissions) AS admitted(admitted_at)
    WHERE admitted_at>statement_timestamp()-interval '1 hour'
    ORDER BY admitted_at
)::timestamptz[] AS recent_admissions
FROM object_replication_auto_repair_schedules s JOIN object_replication_policies p ON p.id=s.policy_id
WHERE s.policy_id=sqlc.arg(policy_id)::text::uuid AND s.enabled AND p.enabled
  AND s.lease_token=sqlc.arg(token)::text::uuid AND s.lease_until>clock_timestamp()
  AND s.scrub_id=sqlc.arg(scrub_id)::text::uuid AND s.scrub_id=(
      SELECT id FROM object_replication_scrubs WHERE policy_id=s.policy_id AND completed_at IS NOT NULL
      ORDER BY started_at DESC,id DESC LIMIT 1
  )
FOR UPDATE OF s;

-- name: RecordAutomaticReplicationRepairAdmission :execrows
UPDATE object_replication_auto_repair_schedules
SET recent_admissions=array_append(sqlc.arg(recent_admissions)::timestamptz[],clock_timestamp())
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND lease_token=sqlc.arg(token)::text::uuid AND lease_until>clock_timestamp();
