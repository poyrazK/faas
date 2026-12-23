-- name: ReadReplicationAuditTarget :one
SELECT p.api_base, a.slug, p.target_bucket_id::text AS target_bucket
FROM object_replication_policies p
JOIN apps a ON a.id=p.app_id AND a.account_id=p.account_id AND a.status<>'deleted'
JOIN object_buckets dst ON dst.id=p.target_bucket_id AND dst.account_id=p.account_id AND dst.app_id=p.app_id
JOIN object_bucket_versioning dv ON dv.bucket_id=dst.id
WHERE p.id=sqlc.arg(policy_id)::text::uuid AND dst.state='ready' AND NOT dst.public_read
  AND dst.backend_fingerprint=p.target_fingerprint
  AND dv.state='ready' AND dv.observed_status='Enabled';

-- name: StartReplicationAudit :one
INSERT INTO object_replication_audits (id,policy_id,end_key)
SELECT sqlc.arg(audit_id)::text::uuid, p.id, coalesce((
    SELECT h.object_key FROM object_replication_heads h
    WHERE h.policy_id=p.id ORDER BY h.object_key DESC LIMIT 1
),'')
FROM object_replication_policies p WHERE p.id=sqlc.arg(policy_id)::text::uuid
ON CONFLICT (policy_id) WHERE completed_at IS NULL
DO UPDATE SET policy_id=excluded.policy_id
RETURNING id::text AS id;

-- name: ReadReplicationAudit :one
SELECT sqlc.embed(a), (
    SELECT c.completed_at FROM object_replication_audits c
    WHERE c.policy_id=a.policy_id AND c.completed_at IS NOT NULL
    ORDER BY c.started_at DESC,c.id DESC LIMIT 1
)::timestamptz AS last_completed_at
FROM object_replication_audits a
WHERE a.policy_id=sqlc.arg(policy_id)::text::uuid
  AND (sqlc.arg(audit_id)::text='' OR a.id=NULLIF(sqlc.arg(audit_id)::text,'')::uuid)
ORDER BY a.started_at DESC,a.id DESC LIMIT 1;

-- name: ListReplicationAuditHeads :many
SELECT object_key,source_version_id::text AS source_version_id,target_version_id::text AS target_version_id,
       coalesce(target_etag,'')::text AS target_etag
FROM object_replication_heads
WHERE policy_id=sqlc.arg(policy_id)::text::uuid
  AND object_key>sqlc.arg(after_key)::text AND object_key<=sqlc.arg(end_key)::text
ORDER BY object_key LIMIT sqlc.arg(page_size)::int;

-- name: LockReplicationAuditPage :one
SELECT true FROM object_replication_audits
WHERE id=sqlc.arg(audit_id)::text::uuid AND policy_id=sqlc.arg(policy_id)::text::uuid
  AND pages=sqlc.arg(expected_pages)::bigint AND completed_at IS NULL FOR UPDATE;

-- name: RecordReplicationAuditFindings :one
WITH observations AS (
    SELECT (value->>'object_key')::text AS object_key, (value->>'source_version_id')::uuid AS source_version_id,
        (value->>'expected_version_id')::uuid AS expected_version_id, (value->>'expected_etag')::text AS expected_etag,
        (value->>'expected_delete_marker')::boolean AS expected_delete_marker,
        (value->>'observed_version_id')::text AS observed_version_id,
        (value->>'observed_delete_marker')::boolean AS observed_delete_marker, (value->>'code')::text AS code
    FROM jsonb_array_elements(sqlc.arg(observations)::jsonb)
), evidence AS (
    SELECT o.object_key,o.expected_version_id,o.expected_delete_marker,o.observed_version_id,o.observed_delete_marker,
        CASE WHEN h.policy_id IS NULL
            OR h.source_version_id IS DISTINCT FROM o.source_version_id
            OR h.target_version_id IS DISTINCT FROM o.expected_version_id
            OR h.target_etag IS DISTINCT FROM NULLIF(o.expected_etag,'')
            OR EXISTS (
                SELECT 1 FROM object_replication_work w
                WHERE w.policy_id=sqlc.arg(policy_id)::text::uuid AND w.object_key=o.object_key AND w.state='pending'
                  AND (w.upload_id IS NOT NULL OR w.multipart_checkpoint IS NOT NULL OR w.delete_receipt_id IS NOT NULL)
            )
            OR EXISTS (
                SELECT 1 FROM object_replication_repairs r
                WHERE r.policy_id=sqlc.arg(policy_id)::text::uuid AND r.object_key=o.object_key
                  AND r.state IN ('pending','blocked')
                  AND (r.upload_id IS NOT NULL OR r.multipart_checkpoint IS NOT NULL OR r.multipart_corruption_checkpoint IS NOT NULL)
            )
        THEN 'deferred' ELSE o.code END AS finding
    FROM observations o
    LEFT JOIN object_replication_heads h ON h.policy_id=sqlc.arg(policy_id)::text::uuid AND h.object_key=o.object_key
), recorded AS (
    INSERT INTO object_replication_audit_findings (audit_id,object_key,code,expected_version_id,
        expected_delete_marker,observed_version_id,observed_delete_marker)
    SELECT sqlc.arg(audit_id)::text::uuid,object_key,finding,expected_version_id,
        expected_delete_marker,observed_version_id,observed_delete_marker
    FROM evidence WHERE finding<>'matched'
)
SELECT count(*) AS keys_reviewed,
       count(*) FILTER (WHERE finding='matched') AS matched,
       count(*) FILTER (WHERE finding='missing') AS missing,
       count(*) FILTER (WHERE finding='head_changed') AS head_changed,
       count(*) FILTER (WHERE finding='unverified') AS unverified,
       count(*) FILTER (WHERE finding='deferred') AS deferred
FROM evidence;

-- name: CheckpointReplicationAudit :exec
UPDATE object_replication_audits
SET cursor_key=sqlc.arg(cursor_key)::text, pages=pages+1, keys_reviewed=keys_reviewed+sqlc.arg(keys_reviewed)::bigint,
    matched=matched+sqlc.arg(matched)::bigint, missing=missing+sqlc.arg(missing)::bigint,
    head_changed=head_changed+sqlc.arg(head_changed)::bigint, unverified=unverified+sqlc.arg(unverified)::bigint,
    deferred=deferred+sqlc.arg(deferred)::bigint, completed_at=CASE WHEN sqlc.arg(done)::boolean THEN now() END
WHERE id=sqlc.arg(audit_id)::text::uuid;

-- name: ListReplicationAuditFindings :many
SELECT object_key,code,expected_version_id::text AS expected_version_id,
       expected_delete_marker,observed_version_id,observed_delete_marker
FROM object_replication_audit_findings
WHERE audit_id=sqlc.arg(audit_id)::text::uuid AND object_key>sqlc.arg(after_key)::text
ORDER BY object_key LIMIT sqlc.arg(page_size)::int;

-- name: ConfigureReplicationAuditSchedule :execrows
INSERT INTO object_replication_audit_schedules AS schedule (policy_id,interval_seconds)
SELECT id,sqlc.arg(interval_seconds)::int
FROM object_replication_policies WHERE id=sqlc.arg(policy_id)::text::uuid
ON CONFLICT (policy_id) DO UPDATE
SET interval_seconds=excluded.interval_seconds,
    configured_at=CASE WHEN schedule.interval_seconds<>excluded.interval_seconds
                       THEN now() ELSE schedule.configured_at END;

-- name: ClaimScheduledReplicationAudit :one
-- An active audit keeps its cursor even when this worker loses its schedule
-- lease. A completed manual audit also satisfies the configured interval.
WITH due AS (
    SELECT s.policy_id
    FROM object_replication_audit_schedules s
    JOIN object_replication_policies p ON p.id=s.policy_id
    WHERE s.policy_id=sqlc.arg(policy_id)::text::uuid AND s.interval_seconds>0 AND p.enabled
      AND (s.lease_until IS NULL OR s.lease_until<=now())
      AND coalesce((
          SELECT a.completed_at FROM object_replication_audits a
          WHERE a.policy_id=s.policy_id AND a.completed_at IS NOT NULL
          ORDER BY a.started_at DESC,a.id DESC LIMIT 1
      ),'-infinity'::timestamptz)+make_interval(secs=>s.interval_seconds)<=now()
    FOR UPDATE OF s SKIP LOCKED
)
UPDATE object_replication_audit_schedules s
SET lease_token=sqlc.arg(token)::text::uuid,
    lease_until=now()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
FROM due
WHERE s.policy_id=due.policy_id
RETURNING true;

-- name: RefreshScheduledReplicationAuditLease :execrows
UPDATE object_replication_audit_schedules s
SET lease_until=now()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
FROM object_replication_policies p
WHERE p.id=s.policy_id AND p.enabled AND s.interval_seconds>0
  AND s.policy_id=sqlc.arg(policy_id)::text::uuid AND s.lease_token=sqlc.arg(token)::text::uuid AND s.lease_until>now();

-- name: ReleaseScheduledReplicationAuditLease :exec
UPDATE object_replication_audit_schedules
SET lease_token=NULL,lease_until=NULL
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND lease_token=sqlc.arg(token)::text::uuid;

-- name: StartReplicationSourceAudit :one
INSERT INTO object_replication_source_audits (id,policy_id,key_marker,version_marker,last_reviewed_key,continued,start_after_key)
SELECT sqlc.arg(audit_id)::text::uuid,p.id,coalesce(previous.key_marker,''),coalesce(previous.version_marker,''),
       coalesce(previous.last_reviewed_key,''),previous.id IS NOT NULL,coalesce(previous.last_reviewed_key,'')
FROM object_replication_policies p
LEFT JOIN object_replication_backfills b ON b.policy_id=p.id
LEFT JOIN LATERAL (
    SELECT a.id,a.key_marker,a.version_marker,a.last_reviewed_key
    FROM object_replication_source_audits a
    WHERE a.policy_id=p.id AND a.completed_at IS NOT NULL
      AND (b.completed_at IS NULL OR a.started_at>=b.completed_at)
    ORDER BY a.started_at DESC,a.id DESC LIMIT 1
) previous ON previous.key_marker<>''
WHERE p.id=sqlc.arg(policy_id)::text::uuid
ON CONFLICT (policy_id) WHERE completed_at IS NULL
DO UPDATE SET policy_id=excluded.policy_id
RETURNING id::text AS id;

-- name: ReadReplicationSourceAudit :one
SELECT a.*
FROM object_replication_source_audits a
WHERE a.policy_id=sqlc.arg(policy_id)::text::uuid
  AND (sqlc.arg(audit_id)::text='' OR a.id=NULLIF(sqlc.arg(audit_id)::text,'')::uuid)
ORDER BY a.started_at DESC,a.id DESC LIMIT 1;

-- name: ReadReplicationSourceAuditEvidence :many
WITH candidates AS (
    SELECT (value->>'object_key')::text AS object_key,(value->>'source_version_id')::uuid AS source_version_id
    FROM jsonb_array_elements(sqlc.arg(candidates)::jsonb)
)
SELECT c.object_key,
       CASE WHEN h.source_version_id=c.source_version_id AND h.target_etag IS NOT NULL THEN 'replicated'
            WHEN w.state='pending' THEN 'queued'
            WHEN w.state='blocked' THEN 'blocked'
            ELSE 'gap' END::text AS coverage_state
FROM candidates c
LEFT JOIN object_replication_heads h ON h.policy_id=sqlc.arg(policy_id)::text::uuid AND h.object_key=c.object_key
LEFT JOIN object_replication_work w ON w.policy_id=sqlc.arg(policy_id)::text::uuid
    AND w.object_key=c.object_key AND w.source_version_id=c.source_version_id AND w.source_etag IS NOT NULL;

-- name: LockReplicationSourceAuditPage :one
SELECT true FROM object_replication_source_audits
WHERE id=sqlc.arg(audit_id)::text::uuid AND policy_id=sqlc.arg(policy_id)::text::uuid
  AND pages=sqlc.arg(expected_pages)::bigint AND completed_at IS NULL FOR UPDATE;

-- name: RecordReplicationSourceAuditBoundary :execrows
INSERT INTO object_replication_source_audit_boundaries (audit_id,key_marker,version_marker)
VALUES (sqlc.arg(audit_id)::text::uuid,sqlc.arg(key_marker),sqlc.arg(version_marker))
ON CONFLICT DO NOTHING;

-- name: RecordReplicationSourceAuditFindings :exec
INSERT INTO object_replication_source_audit_findings (audit_id,object_key,source_version_id,code)
SELECT sqlc.arg(audit_id)::text::uuid,(value->>'key')::text,(value->>'source_version_id')::uuid,(value->>'code')::text
FROM jsonb_array_elements(sqlc.arg(findings)::jsonb);

-- name: CheckpointReplicationSourceAudit :one
UPDATE object_replication_source_audits
SET key_marker=sqlc.arg(key_marker),version_marker=sqlc.arg(version_marker),last_reviewed_key=sqlc.arg(last_reviewed_key),
    pages=pages+1,versions_scanned=versions_scanned+sqlc.arg(scanned)::bigint,
    current_skipped=current_skipped+sqlc.arg(skipped)::bigint,replicated=replicated+sqlc.arg(replicated)::bigint,
    queued=queued+sqlc.arg(queued)::bigint,blocked=blocked+sqlc.arg(blocked)::bigint,gaps=gaps+sqlc.arg(gaps)::bigint,
    deferred=deferred+sqlc.arg(deferred)::bigint,unverified=unverified+sqlc.arg(unverified)::bigint,
    completed_at=CASE WHEN sqlc.arg(key_marker)=''
        OR started_at<=statement_timestamp()-make_interval(secs=>sqlc.arg(window_seconds)::int)
        THEN statement_timestamp() END
WHERE id=sqlc.arg(audit_id)::text::uuid
RETURNING (completed_at IS NOT NULL)::boolean AS done;

-- name: FinishExpiredReplicationSourceAudit :execrows
UPDATE object_replication_source_audits
SET interrupted=true,completed_at=statement_timestamp()
WHERE id=sqlc.arg(audit_id)::text::uuid AND policy_id=sqlc.arg(policy_id)::text::uuid
  AND pages=sqlc.arg(expected_pages)::bigint AND completed_at IS NULL
  AND started_at<=statement_timestamp()-make_interval(secs=>sqlc.arg(window_seconds)::int);

-- name: ListReplicationSourceAuditFindings :many
SELECT object_key,source_version_id::text AS source_version_id,code
FROM object_replication_source_audit_findings
WHERE audit_id=sqlc.arg(audit_id)::text::uuid AND object_key>sqlc.arg(after_key)::text
ORDER BY object_key LIMIT sqlc.arg(page_size)::int;

-- name: ListReplicationSourceOpenGaps :many
SELECT coalesce(g.object_key,'')::text AS object_key,
       coalesce(g.audit_id::text,'')::text AS audit_id,
       coalesce(g.source_version_id::text,'')::text AS source_version_id
FROM object_replication_policies p
LEFT JOIN LATERAL (
    SELECT g.object_key,g.audit_id,g.source_version_id
    FROM object_replication_source_open_gaps g
    WHERE g.policy_id=p.id AND g.object_key>sqlc.arg(after_key)::text COLLATE "C"
    ORDER BY g.object_key LIMIT sqlc.arg(page_size)::int
) g ON true
WHERE p.id=sqlc.arg(policy_id)::text::uuid
ORDER BY g.object_key;

-- name: ListReplicationSourceReplayGaps :many
SELECT object_key,source_version_id::text AS source_version_id
FROM object_replication_source_audit_findings
WHERE audit_id=sqlc.arg(audit_id)::text::uuid AND code='gap' AND object_key>sqlc.arg(after_key)::text
ORDER BY object_key LIMIT sqlc.arg(page_size)::int;

-- name: ReadReplicationSourceReplayState :one
SELECT coalesce(w.id,0)::bigint AS work_id,coalesce(w.object_key,'')::text AS work_key,
       coalesce(w.state,'')::text AS work_state,(w.source_etag IS NOT NULL)::boolean AS work_is_copy,
       coalesce(h.source_version_id=f.source_version_id,false)::boolean AS has_head,
       coalesce(w.state='superseded' AND w.delete_receipt_id IS NULL AND h.policy_id IS NULL AND (
           (w.upload_id IS NULL AND w.payload_proof IS NULL AND w.multipart_checkpoint IS NULL)
           OR (w.multipart_checkpoint IS NOT NULL AND u.id IS NOT NULL)
       ),false)::boolean AS can_rearm
FROM object_replication_source_audit_findings f
JOIN object_replication_source_audits a ON a.id=f.audit_id
JOIN object_replication_policies p ON p.id=a.policy_id
LEFT JOIN object_replication_work w ON w.policy_id=p.id AND w.source_version_id=f.source_version_id
LEFT JOIN object_replication_heads h ON h.policy_id=p.id AND h.object_key=f.object_key
LEFT JOIN object_storage_multipart_uploads u ON u.id=w.upload_id AND u.bucket_id=p.target_bucket_id
    AND u.account_id=p.account_id AND u.app_id=p.app_id AND u.object_key=w.object_key AND u.size_bytes=w.size_bytes
    AND u.fixed_admission AND u.state IN ('aborted','expired')
    AND u.completion_version_id='' AND u.completion_etag=''
WHERE p.id=sqlc.arg(policy_id)::text::uuid AND f.audit_id=sqlc.arg(audit_id)::text::uuid
  AND a.completed_at IS NOT NULL AND f.code='gap' AND starts_with(f.object_key,p.prefix)
  AND f.object_key=sqlc.arg(object_key)::text AND f.source_version_id=sqlc.arg(source_version_id)::text::uuid;

-- name: EnqueueReplicationSourceReplay :one
-- The completed audit authorizes replay of this exact finding. Share the
-- ordinary copy queue's identity with both live capture and backfill.
INSERT INTO object_replication_work AS w (policy_id,event_id,object_key,source_version_id,source_etag,size_bytes)
SELECT p.id,'source-replay:'||f.audit_id::text||':'||f.source_version_id::text,
       f.object_key,f.source_version_id,sqlc.arg(source_etag)::text,sqlc.arg(size_bytes)::bigint
FROM object_replication_source_audit_findings f
JOIN object_replication_source_audits a ON a.id=f.audit_id
JOIN object_replication_policies p ON p.id=a.policy_id
WHERE p.id=sqlc.arg(policy_id)::text::uuid AND f.audit_id=sqlc.arg(audit_id)::text::uuid
  AND a.completed_at IS NOT NULL AND f.code='gap' AND starts_with(f.object_key,p.prefix)
  AND f.object_key=sqlc.arg(object_key)::text AND f.source_version_id=sqlc.arg(source_version_id)::text::uuid
  AND NOT EXISTS (
      SELECT 1 FROM object_replication_heads h
      WHERE h.policy_id=p.id AND h.object_key=f.object_key AND h.source_version_id=f.source_version_id
  )
ON CONFLICT (policy_id,source_version_id) DO UPDATE
SET state='pending', event_id=EXCLUDED.event_id, enqueued_at=now(), available_at=now(),
    finished_at=NULL, attempts=0, confirmed_failures=0, retry_streak=0, error_code='',
    upload_id=NULL, payload_proof=NULL, multipart_checkpoint=NULL
WHERE w.state='superseded' AND w.object_key=EXCLUDED.object_key
  AND w.source_etag=EXCLUDED.source_etag AND w.size_bytes=EXCLUDED.size_bytes
  AND w.delete_receipt_id IS NULL
  AND (
      (w.upload_id IS NULL AND w.payload_proof IS NULL AND w.multipart_checkpoint IS NULL)
      OR (w.multipart_checkpoint IS NOT NULL AND EXISTS (
          SELECT 1 FROM object_replication_policies p
          JOIN object_storage_multipart_uploads u ON u.id=w.upload_id AND u.bucket_id=p.target_bucket_id
              AND u.account_id=p.account_id AND u.app_id=p.app_id AND u.object_key=w.object_key AND u.size_bytes=w.size_bytes
          WHERE p.id=w.policy_id AND u.fixed_admission AND u.state IN ('aborted','expired')
            AND u.completion_version_id='' AND u.completion_etag=''
      ))
  )
  AND NOT EXISTS (
      SELECT 1 FROM object_replication_heads h WHERE h.policy_id=w.policy_id AND h.object_key=w.object_key
  )
RETURNING w.id,w.state;

-- name: ConfigureReplicationSourceAuditSchedule :execrows
INSERT INTO object_replication_source_audit_schedules AS schedule (policy_id,interval_seconds)
SELECT id,sqlc.arg(interval_seconds)::int
FROM object_replication_policies WHERE id=sqlc.arg(policy_id)::text::uuid
ON CONFLICT (policy_id) DO UPDATE
SET interval_seconds=excluded.interval_seconds,
    configured_at=CASE WHEN schedule.interval_seconds<>excluded.interval_seconds
                       THEN now() ELSE schedule.configured_at END;

-- name: ClaimScheduledReplicationSourceAudit :one
-- A manual source audit satisfies the cadence if it started after backfill.
WITH due AS (
    SELECT s.policy_id
    FROM object_replication_source_audit_schedules s
    JOIN object_replication_policies p ON p.id=s.policy_id
    JOIN object_replication_backfills b ON b.policy_id=p.id AND b.completed_at IS NOT NULL
    WHERE s.policy_id=sqlc.arg(policy_id)::text::uuid AND s.interval_seconds>0 AND p.enabled
      AND (s.lease_until IS NULL OR s.lease_until<=now())
      AND coalesce((
          SELECT a.completed_at FROM object_replication_source_audits a
          WHERE a.policy_id=s.policy_id AND a.completed_at IS NOT NULL
            AND NOT a.interrupted AND a.started_at>=b.completed_at
          ORDER BY a.started_at DESC,a.id DESC LIMIT 1
      ),'-infinity'::timestamptz)+make_interval(secs=>s.interval_seconds)<=now()
    FOR UPDATE OF s SKIP LOCKED
)
UPDATE object_replication_source_audit_schedules s
SET lease_token=sqlc.arg(token)::text::uuid,
    lease_until=now()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
FROM due
WHERE s.policy_id=due.policy_id
RETURNING true;

-- name: RefreshScheduledReplicationSourceAuditLease :execrows
UPDATE object_replication_source_audit_schedules s
SET lease_until=now()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
FROM object_replication_policies p
JOIN object_replication_backfills b ON b.policy_id=p.id AND b.completed_at IS NOT NULL
WHERE p.id=s.policy_id AND p.enabled AND s.interval_seconds>0
  AND s.policy_id=sqlc.arg(policy_id)::text::uuid AND s.lease_token=sqlc.arg(token)::text::uuid AND s.lease_until>now();

-- name: ReleaseScheduledReplicationSourceAuditLease :exec
UPDATE object_replication_source_audit_schedules
SET lease_token=NULL,lease_until=NULL
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND lease_token=sqlc.arg(token)::text::uuid;

-- name: StartReplicationScrub :one
INSERT INTO object_replication_scrubs (id,policy_id,end_key)
SELECT sqlc.arg(scrub_id)::text::uuid,p.id,coalesce((
    SELECT h.object_key FROM object_replication_heads h
    WHERE h.policy_id=p.id AND h.target_etag IS NOT NULL ORDER BY h.object_key DESC LIMIT 1
),'')
FROM object_replication_policies p WHERE p.id=sqlc.arg(policy_id)::text::uuid
ON CONFLICT (policy_id) WHERE completed_at IS NULL
DO UPDATE SET policy_id=excluded.policy_id
RETURNING id::text AS id;

-- name: ReadReplicationScrub :one
SELECT *
FROM object_replication_scrubs
WHERE policy_id=sqlc.arg(policy_id)::text::uuid
  AND (sqlc.arg(scrub_id)::text='' OR id=NULLIF(sqlc.arg(scrub_id)::text,'')::uuid)
ORDER BY started_at DESC,id DESC LIMIT 1;

-- name: ClaimReplicationScrub :execrows
UPDATE object_replication_scrubs
SET lease_token=sqlc.arg(token)::text::uuid,lease_until=now()+make_interval(secs=>sqlc.arg(lease_seconds)::int)
WHERE id=sqlc.arg(scrub_id)::text::uuid AND policy_id=sqlc.arg(policy_id)::text::uuid AND completed_at IS NULL
  AND (lease_until IS NULL OR lease_until<=now() OR lease_token=sqlc.arg(token)::text::uuid);

-- name: ReleaseReplicationScrub :exec
UPDATE object_replication_scrubs
SET lease_token=NULL,lease_until=NULL
WHERE id=sqlc.arg(scrub_id)::text::uuid AND lease_token=sqlc.arg(token)::text::uuid;

-- name: ListReplicationScrubHeads :many
-- Match completed copy or repair proof to both immutable versions of this head.
WITH heads AS (
    SELECT policy_id,object_key,source_version_id,target_version_id,target_etag
    FROM object_replication_heads
    WHERE policy_id=sqlc.arg(policy_id)::text::uuid
      AND ((sqlc.arg(exact_key)::text<>'' AND object_key=sqlc.arg(exact_key)::text
            AND (target_etag IS NOT NULL OR sqlc.arg(include_delete_marker)::boolean))
           OR (sqlc.arg(exact_key)::text='' AND target_etag IS NOT NULL
               AND object_key>sqlc.arg(after_key)::text AND object_key<=sqlc.arg(end_key)::text))
    ORDER BY object_key LIMIT sqlc.arg(page_size)::int
)
SELECT h.object_key,h.source_version_id::text AS source_version_id,h.target_version_id::text AS target_version_id,
       coalesce(h.target_etag,'')::text AS target_etag,
       coalesce(w.size_bytes,r.size_bytes,0)::bigint AS size_bytes,
       coalesce(w.payload_proof->>'sha256',r.sha256,'')::text AS sha256
FROM heads h
LEFT JOIN object_replication_work w ON w.policy_id=h.policy_id AND w.object_key=h.object_key
    AND w.source_version_id=h.source_version_id AND w.target_version_id=h.target_version_id
    AND w.state='completed' AND w.payload_proof->>'sha256' IS NOT NULL
LEFT JOIN LATERAL (
    SELECT coalesce(r.multipart_corruption_size_bytes,r.multipart_size_bytes,r.size_bytes)::bigint AS size_bytes,r.payload_proof->>'sha256' AS sha256
    FROM object_replication_repairs r
    WHERE w.id IS NULL AND r.policy_id=h.policy_id AND r.object_key=h.object_key
      AND r.source_version_id=h.source_version_id AND r.target_version_id=h.target_version_id
      AND r.state='completed' AND r.payload_proof->>'sha256' IS NOT NULL
    ORDER BY r.finished_at DESC,r.id DESC LIMIT 1
) r ON true
ORDER BY h.object_key;

-- name: CheckpointReplicationScrub :one
WITH checked AS (
    SELECT CASE WHEN EXISTS (
        SELECT 1 FROM object_replication_heads h
        WHERE h.policy_id=sqlc.arg(policy_id)::text::uuid AND h.object_key=sqlc.arg(object_key)::text
          AND h.source_version_id=sqlc.arg(source_version_id)::text::uuid
          AND h.target_version_id=sqlc.arg(target_version_id)::text::uuid
          AND h.target_etag=sqlc.arg(target_etag)::text
    ) THEN sqlc.arg(outcome)::text ELSE 'deferred' END AS outcome
), advanced AS (
    UPDATE object_replication_scrubs s
    SET cursor_key=sqlc.arg(object_key)::text,next_read_bytes=0,bytes_read=bytes_read+sqlc.arg(bytes_read)::bigint,
        verified=verified+(checked.outcome='verified')::int,
        mismatches=mismatches+(checked.outcome='checksum_mismatch')::int,
        unverified=unverified+(checked.outcome='unverified')::int,
        deferred=deferred+(checked.outcome='deferred')::int,
        unproven=unproven+(checked.outcome='unproven')::int
    FROM checked
    WHERE s.id=sqlc.arg(scrub_id)::text::uuid AND s.policy_id=sqlc.arg(policy_id)::text::uuid
      AND s.completed_at IS NULL AND s.lease_token=sqlc.arg(token)::text::uuid AND s.lease_until>now()
      AND s.cursor_key=sqlc.arg(previous_key)::text AND s.cursor_key<sqlc.arg(object_key)::text
    RETURNING s.id,checked.outcome
), finding AS (
    INSERT INTO object_replication_scrub_findings (scrub_id,object_key,target_version_id,code)
    SELECT id,sqlc.arg(object_key)::text,sqlc.arg(target_version_id)::text::uuid,outcome FROM advanced
    WHERE outcome<>'verified'
)
SELECT outcome::text FROM advanced;

-- name: CompleteReplicationScrub :execrows
UPDATE object_replication_scrubs
SET completed_at=now(),lease_token=NULL,lease_until=NULL
WHERE id=sqlc.arg(scrub_id)::text::uuid AND policy_id=sqlc.arg(policy_id)::text::uuid AND completed_at IS NULL
  AND lease_token=sqlc.arg(token)::text::uuid AND lease_until>now();

-- name: ListReplicationScrubFindings :many
SELECT object_key,target_version_id::text AS target_version_id,code
FROM object_replication_scrub_findings
WHERE scrub_id=sqlc.arg(scrub_id)::text::uuid AND object_key>sqlc.arg(after_key)::text
ORDER BY object_key LIMIT sqlc.arg(page_size)::int;

-- name: ConfigureReplicationScrubSchedule :execrows
INSERT INTO object_replication_scrub_schedules AS schedule (policy_id,interval_seconds,batch_bytes)
SELECT id,sqlc.arg(interval_seconds)::int,sqlc.arg(batch_bytes)::bigint
FROM object_replication_policies WHERE id=sqlc.arg(policy_id)::text::uuid
ON CONFLICT (policy_id) DO UPDATE
SET interval_seconds=excluded.interval_seconds,
    batch_bytes=excluded.batch_bytes,
    configured_at=CASE WHEN schedule.interval_seconds<>excluded.interval_seconds
                       THEN now() ELSE schedule.configured_at END;

-- name: ClaimReplicationScrubSchedule :one
-- Reserve a paced batch slot before claiming the existing scrub lease. Both
-- claims commit in the same transaction.
WITH due AS (
    SELECT s.policy_id,coalesce(a.id::text,'')::text AS active_scrub_id
    FROM object_replication_scrub_schedules s
    JOIN object_replication_policies p ON p.id=s.policy_id
    LEFT JOIN object_replication_scrubs a ON a.policy_id=p.id AND a.completed_at IS NULL
    WHERE s.policy_id=sqlc.arg(policy_id)::text::uuid AND s.interval_seconds>0 AND p.enabled
      AND s.next_batch_at<=now()
      AND (
          (a.id IS NOT NULL AND (a.lease_until IS NULL OR a.lease_until<=now()))
          OR (a.id IS NULL AND coalesce((
              SELECT c.completed_at FROM object_replication_scrubs c
              WHERE c.policy_id=s.policy_id AND c.completed_at IS NOT NULL
              ORDER BY c.started_at DESC,c.id DESC LIMIT 1
          ),'-infinity'::timestamptz)+make_interval(secs=>s.interval_seconds)<=now())
      )
    FOR UPDATE OF s SKIP LOCKED
)
UPDATE object_replication_scrub_schedules s
SET next_batch_at=now()+interval '1 minute'
FROM due WHERE s.policy_id=due.policy_id
RETURNING s.batch_bytes,due.active_scrub_id;

-- name: MarkReplicationScrubBudgetWait :execrows
UPDATE object_replication_scrubs
SET next_read_bytes=sqlc.arg(next_read_bytes)::bigint
WHERE id=sqlc.arg(scrub_id)::text::uuid AND completed_at IS NULL
  AND lease_token=sqlc.arg(token)::text::uuid AND lease_until>now();

-- name: ListOpenReplicationIntegrityFindings :many
SELECT object_key,target_version_id::text AS target_version_id,
       first_detected_at::timestamptz AS first_detected_at,last_detected_at::timestamptz AS last_detected_at,state,
       coalesce(repair_id::text,'')::text AS repair_id
FROM object_replication_integrity_findings
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND state IN ('awaiting_repair','queued','blocked')
  AND object_key>sqlc.arg(after_key)::text
ORDER BY object_key LIMIT sqlc.arg(page_size)::int;

-- name: ListRepairedReplicationIntegrityFindings :many
SELECT object_key,target_version_id::text AS target_version_id,
       first_detected_at::timestamptz AS first_detected_at,last_detected_at::timestamptz AS last_detected_at,
       coalesce(repair_id::text,'')::text AS repair_id,
       coalesce(replacement_version_id::text,'')::text AS replacement_version_id,repaired_at
FROM object_replication_integrity_findings
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND state='repaired'
ORDER BY repaired_at DESC NULLS LAST,object_key,target_version_id LIMIT 20;

-- name: ReadReplicaReadinessPolicy :one
SELECT p.prefix,p.source_bucket_id::text AS source_bucket,p.target_bucket_id::text AS target_bucket,
       p.enabled,p.replicate_delete_markers,now()::timestamptz AS snapshot_at,
       q.pending,q.blocked,q.oldest_work_at
FROM object_replication_policies p
CROSS JOIN LATERAL (
    SELECT count(*) FILTER (WHERE w.state='pending')::bigint AS pending,
           count(*) FILTER (WHERE w.state='blocked')::bigint AS blocked,
           min(w.enqueued_at)::timestamptz AS oldest_work_at
    FROM object_replication_work w WHERE w.policy_id=p.id AND w.state IN ('pending','blocked')
) q
WHERE p.id=sqlc.arg(policy_id)::text::uuid;

-- name: ListReplicaReadinessChecksumFindings :many
SELECT DISTINCT object_key,target_version_id::text AS target_version_id
FROM object_replication_integrity_findings
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND object_key=ANY(sqlc.arg(object_keys)::text[])
  AND target_version_id IN (SELECT unnest(sqlc.arg(target_version_ids)::text[])::uuid);

-- name: ListReplicaReadinessCompletionHeads :many
SELECT h.object_key,h.source_version_id::text AS source_version_id,h.target_version_id::text AS target_version_id,
       coalesce(h.target_etag,'')::text AS target_etag,
       EXISTS (
           SELECT 1 FROM object_replication_integrity_findings f
           WHERE f.policy_id=h.policy_id AND f.object_key=h.object_key AND f.target_version_id=h.target_version_id
       ) AS checksum_finding
FROM object_replication_heads h
WHERE h.policy_id=sqlc.arg(policy_id)::text::uuid AND h.object_key=ANY(sqlc.arg(object_keys)::text[]);

-- name: ReadCompletedReplicationSourceAudit :one
SELECT * FROM object_replication_source_audits
WHERE policy_id=sqlc.arg(policy_id)::text::uuid AND completed_at IS NOT NULL
ORDER BY started_at DESC,id DESC LIMIT 1;
