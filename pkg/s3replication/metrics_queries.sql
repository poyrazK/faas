-- name: ReplicationMetricPolicies :many
SELECT p.id::text AS policy_id, src.backend_id AS source_backend, dst.backend_id AS target_backend,
       p.enabled,
       coalesce(p.lease_until>now(),false)::boolean AS lease_active,
       coalesce(extract(epoch FROM p.lease_until),0)::float8 AS lease_expires,
       coalesce(extract(epoch FROM (SELECT max(o.last_progress_at)
           FROM object_replication_observations o WHERE o.policy_id=p.id)),0)::float8 AS last_progress,
       coalesce(extract(epoch FROM (SELECT max(o.last_verified_at)
           FROM object_replication_observations o WHERE o.policy_id=p.id)),0)::float8 AS last_verified,
       (b.policy_id IS NOT NULL)::boolean AS backfill_started,
       (b.completed_at IS NOT NULL)::boolean AS backfill_enumerated,
       coalesce(b.pages,0)::bigint AS backfill_pages,
       coalesce(b.versions_scanned,0)::bigint AS backfill_versions
FROM object_replication_policies p
JOIN object_buckets src ON src.id=p.source_bucket_id
JOIN object_buckets dst ON dst.id=p.target_bucket_id
LEFT JOIN object_replication_backfills b ON b.policy_id=p.id;

-- name: ReplicationMetricQueue :many
-- Keep the same per-key eligibility as Store.Claim. A ready row still needs
-- its policy lease. Delayed retries and rows behind earlier work stay visible.
WITH queue AS (
    SELECT w.policy_id, w.enqueued_at, greatest(w.enqueued_at,w.available_at) AS due_at,
        CASE WHEN starts_with(w.event_id,'backfill:') THEN 'backfill' ELSE 'live' END AS origin,
        CASE WHEN w.state='blocked' THEN 'blocked'
             WHEN w.available_at>now() THEN 'delayed'
             WHEN EXISTS (
                SELECT 1 FROM object_replication_repairs r
                WHERE r.policy_id=w.policy_id AND r.object_key=w.object_key AND r.state IN ('pending','blocked')
                  AND w.upload_id IS NULL AND w.multipart_checkpoint IS NULL AND w.delete_receipt_id IS NULL
             ) THEN 'key_wait'
             WHEN EXISTS (
                SELECT 1 FROM object_replication_work x
                WHERE x.policy_id=w.policy_id AND x.object_key=w.object_key AND x.id<>w.id
                  AND (x.state='blocked' AND (x.error_code NOT IN ('pilot_size_limit','multipart_unsupported') OR x.upload_id IS NOT NULL
                         OR x.multipart_checkpoint IS NOT NULL OR x.delete_receipt_id IS NOT NULL)
                      OR x.state='pending'
                       AND (x.upload_id IS NOT NULL OR x.multipart_checkpoint IS NOT NULL
                            OR x.delete_receipt_id IS NOT NULL
                            OR w.upload_id IS NULL AND w.multipart_checkpoint IS NULL AND w.delete_receipt_id IS NULL AND x.id<w.id))
             ) THEN 'key_wait'
             ELSE 'ready' END AS queue_state
    FROM object_replication_work w
    WHERE w.state IN ('pending','blocked')
)
SELECT policy_id::text AS policy_id, origin::text, queue_state::text, count(*) AS work_items,
       greatest(0,extract(epoch FROM now()-min(enqueued_at)))::float8 AS oldest,
       greatest(0,extract(epoch FROM now()-min(due_at)))::float8 AS oldest_due
FROM queue GROUP BY policy_id,origin,queue_state;

-- name: ReplicationMetricOperations :many
SELECT policy_id::text AS policy_id,operation,verified_count,verified_seconds,latency_buckets,recovery_attempts,
       object_replication_latency_bounds()::double precision[] AS bucket_bounds
FROM object_replication_observations;

-- name: ReplicationRepairQueue :many
-- Match ClaimReplicationRepair's eligibility. The multipart retry time
-- overrides the legacy available_at sentinel on multipart repairs.
WITH queue AS (
    SELECT r.policy_id, greatest(r.enqueued_at,coalesce(r.multipart_corruption_available_at,r.corruption_available_at,r.multipart_available_at,r.available_at)) AS due_at,
        CASE WHEN r.state='blocked' THEN 'blocked'
             WHEN coalesce(r.multipart_corruption_available_at,r.corruption_available_at,r.multipart_available_at,r.available_at)>now() THEN 'delayed'
             WHEN EXISTS (
                SELECT 1 FROM object_replication_work w
                WHERE w.policy_id=r.policy_id AND w.object_key=r.object_key AND w.state IN ('pending','blocked')
                  AND (w.upload_id IS NOT NULL OR w.multipart_checkpoint IS NOT NULL OR w.delete_receipt_id IS NOT NULL)
             ) THEN 'key_wait'
             ELSE 'ready' END AS queue_state
    FROM object_replication_repairs r
    WHERE r.state IN ('pending','blocked')
      AND (sqlc.arg(policy_id)::text='' OR r.policy_id=NULLIF(sqlc.arg(policy_id)::text,'')::uuid)
), counts AS (
    SELECT policy_id, count(*) FILTER (WHERE queue_state='ready') AS ready,
        count(*) FILTER (WHERE queue_state='delayed') AS delayed,
        count(*) FILTER (WHERE queue_state='key_wait') AS key_wait,
        count(*) FILTER (WHERE queue_state='blocked') AS blocked,
        min(due_at) FILTER (WHERE queue_state='ready') AS oldest_ready_at
    FROM queue GROUP BY policy_id
)
SELECT p.id::text AS policy_id,
       coalesce(c.ready,0)::bigint AS ready, coalesce(c.delayed,0)::bigint AS delayed,
       coalesce(c.key_wait,0)::bigint AS key_wait, coalesce(c.blocked,0)::bigint AS blocked,
       greatest(0,extract(epoch FROM now()-c.oldest_ready_at))::float8 AS oldest_ready_seconds,
       verified.finished_at AS last_verified_at,
       coalesce(extract(epoch FROM greatest(verified.finished_at,superseded.finished_at)),0)::float8 AS last_progress
FROM object_replication_policies p
LEFT JOIN counts c ON c.policy_id=p.id
LEFT JOIN LATERAL (
    SELECT finished_at FROM object_replication_repairs
    WHERE policy_id=p.id AND state='completed' AND finished_at IS NOT NULL
    ORDER BY finished_at DESC LIMIT 1
) verified ON true
LEFT JOIN LATERAL (
    SELECT finished_at FROM object_replication_repairs
    WHERE policy_id=p.id AND state='superseded' AND finished_at IS NOT NULL
    ORDER BY finished_at DESC LIMIT 1
) superseded ON true
WHERE sqlc.arg(policy_id)::text='' OR p.id=NULLIF(sqlc.arg(policy_id)::text,'')::uuid;

-- name: ReplicationRepairMetricOperations :many
SELECT policy_id::text AS policy_id,operation,verified_count,verified_seconds,latency_buckets,
       object_replication_latency_bounds()::double precision[] AS bucket_bounds
FROM object_replication_repair_observations;

-- name: ReplicationMetricAudits :many
-- Keep completed findings visible while the next audit is still in progress.
SELECT p.id::text AS policy_id, coalesce(s.interval_seconds,0)::int AS interval_seconds,
       EXISTS (
           SELECT 1 FROM object_replication_audits a WHERE a.policy_id=p.id AND a.completed_at IS NULL
       )::boolean AS active,
       c.completed_at AS last_completed_at, coalesce(c.keys_reviewed,0)::bigint AS keys_reviewed,
       coalesce(c.missing,0)::bigint AS missing,
       coalesce(c.head_changed,0)::bigint AS head_changed, coalesce(c.unverified,0)::bigint AS unverified,
       coalesce(c.deferred,0)::bigint AS deferred,
       (CASE WHEN s.interval_seconds>0 THEN
           greatest(s.configured_at,c.completed_at)+make_interval(secs=>s.interval_seconds)
       END)::timestamptz AS freshness_deadline
FROM object_replication_policies p
LEFT JOIN object_replication_audit_schedules s ON s.policy_id=p.id
LEFT JOIN LATERAL (
    SELECT completed_at, keys_reviewed, missing, head_changed, unverified, deferred
    FROM object_replication_audits
    WHERE policy_id=p.id AND completed_at IS NOT NULL
    ORDER BY started_at DESC,id DESC LIMIT 1
) c ON true
WHERE sqlc.arg(policy_id)::text='' OR p.id=NULLIF(sqlc.arg(policy_id)::text,'')::uuid;

-- name: ReplicationMetricSourceAudits :many
SELECT p.id::text AS policy_id, c.completed_at, coalesce(s.interval_seconds,0)::int AS interval_seconds,
       coalesce(c.started_at>=b.completed_at,false)::boolean AS after_backfill,
       coalesce(c.replicated,0)::bigint AS replicated, coalesce(c.queued,0)::bigint AS queued,
       coalesce(c.blocked,0)::bigint AS blocked, open_gaps.count AS gaps,
       coalesce(c.deferred,0)::bigint AS deferred, coalesce(c.unverified,0)::bigint AS unverified,
       coalesce(c.current_skipped,0)::bigint AS current_skipped,
       (CASE WHEN s.interval_seconds>0 AND b.completed_at IS NOT NULL THEN
           greatest(s.configured_at,b.completed_at,(
               SELECT successful.completed_at FROM object_replication_source_audits successful
               WHERE successful.policy_id=p.id AND successful.completed_at IS NOT NULL
                 AND NOT successful.interrupted AND successful.started_at>=b.completed_at
               ORDER BY successful.started_at DESC,successful.id DESC LIMIT 1
           ))
           +make_interval(secs=>s.interval_seconds)
       END)::timestamptz AS freshness_deadline
FROM object_replication_policies p
LEFT JOIN object_replication_backfills b ON b.policy_id=p.id
LEFT JOIN object_replication_source_audit_schedules s ON s.policy_id=p.id
LEFT JOIN LATERAL (
    SELECT started_at,completed_at,replicated,queued,blocked,deferred,unverified,current_skipped
    FROM object_replication_source_audits
    WHERE policy_id=p.id AND completed_at IS NOT NULL
    ORDER BY started_at DESC,id DESC LIMIT 1
) c ON true
CROSS JOIN LATERAL (
    -- A later, completed window supersedes a gap only inside its observed
    -- key range and only if it did not defer or fail to verify that key.
    SELECT count(DISTINCT f.object_key)::bigint AS count
    FROM object_replication_source_audits a
    JOIN object_replication_source_audit_findings f ON f.audit_id=a.id AND f.code='gap'
    WHERE a.policy_id=p.id AND a.completed_at IS NOT NULL
      AND (b.completed_at IS NULL OR c.started_at<b.completed_at OR a.started_at>=b.completed_at)
      AND NOT EXISTS (
          SELECT 1 FROM object_replication_source_audits newer
          WHERE newer.policy_id=a.policy_id AND newer.completed_at IS NOT NULL
            AND (newer.started_at,newer.id)>(a.started_at,a.id)
            AND f.object_key COLLATE "C">coalesce(newer.start_after_key,CASE WHEN NOT newer.continued THEN '' END) COLLATE "C"
            AND (newer.key_marker='' AND NOT newer.interrupted
                 OR f.object_key COLLATE "C"<=newer.last_reviewed_key COLLATE "C")
            AND NOT EXISTS (
                SELECT 1 FROM object_replication_source_audit_findings n
                WHERE n.audit_id=newer.id AND n.object_key=f.object_key AND n.code IN ('deferred','unverified')
            )
      )
) open_gaps
WHERE sqlc.arg(policy_id)::text='' OR p.id=NULLIF(sqlc.arg(policy_id)::text,'')::uuid;

-- name: ReplicationMetricScrubs :many
SELECT p.id::text AS policy_id,c.completed_at,
       coalesce(s.interval_seconds,0)::int AS interval_seconds,
       coalesce(s.batch_bytes,0)::bigint AS batch_bytes,
       (CASE WHEN s.interval_seconds>0 THEN
           greatest(s.configured_at,c.completed_at)+make_interval(secs=>s.interval_seconds)
       END)::timestamptz AS freshness_deadline,
       (a.id IS NOT NULL)::boolean AS active,
       coalesce(a.bytes_read,0)::bigint AS active_bytes_read,
       coalesce(a.verified+a.mismatches+a.unverified+a.deferred+a.unproven,0)::bigint AS active_objects_reviewed,
       coalesce(greatest(a.mismatches,c.mismatches),0)::bigint AS confirmed_mismatches,
       (CASE WHEN s.interval_seconds>0 AND a.next_read_bytes>s.batch_bytes THEN a.next_read_bytes ELSE 0 END)::bigint AS next_read_bytes,
       coalesce(c.bytes_read,0)::bigint AS bytes_read,coalesce(c.verified,0)::bigint AS verified,
       coalesce(c.mismatches,0)::bigint AS mismatches,coalesce(c.unverified,0)::bigint AS unverified,
       coalesce(c.deferred,0)::bigint AS deferred,coalesce(c.unproven,0)::bigint AS unproven
FROM object_replication_policies p
LEFT JOIN object_replication_scrub_schedules s ON s.policy_id=p.id
LEFT JOIN object_replication_scrubs a ON a.policy_id=p.id AND a.completed_at IS NULL
LEFT JOIN LATERAL (
    SELECT completed_at,bytes_read,verified,mismatches,unverified,deferred,unproven
    FROM object_replication_scrubs
    WHERE policy_id=p.id AND completed_at IS NOT NULL
    ORDER BY started_at DESC,id DESC LIMIT 1
) c ON true
WHERE sqlc.arg(policy_id)::text='' OR p.id=NULLIF(sqlc.arg(policy_id)::text,'')::uuid;

-- name: CanReadReplicationIntegrity :one
SELECT coalesce(has_table_privilege(to_regclass('public.object_replication_integrity_findings'),'SELECT'),false)::boolean;

-- name: ReplicationMetricIntegrity :many
SELECT p.id::text AS policy_id,
       count(f.target_version_id)::bigint AS open_findings,
       count(*) FILTER (WHERE f.state='awaiting_repair')::bigint AS awaiting_repair,
       count(*) FILTER (WHERE f.state='queued')::bigint AS queued,
       count(*) FILTER (WHERE f.state='blocked')::bigint AS blocked,
       min(f.first_detected_at)::timestamptz AS oldest_open_at
FROM object_replication_policies p
LEFT JOIN object_replication_integrity_findings f ON f.policy_id=p.id AND f.state IN ('awaiting_repair','queued','blocked')
WHERE sqlc.arg(policy_id)::text='' OR p.id=NULLIF(sqlc.arg(policy_id)::text,'')::uuid
GROUP BY p.id;
