-- name: ListReferencedSnapshotCaptureKeys :many
-- ADR-20261114182830: every snapshot memory key a row still references, so
-- a compute node can drop cached captures nothing references. use is 'live'
-- for a non-stale snapshot (evicted last), 'stale' for a stale one (evicted
-- first) and 'other' for branch captures, crash captures and in-flight live
-- migrations, which reference captures outside the snapshots table. A warm
-- sandbox snapshot is only in its node's cache, so it is 'live' until retired.
-- A sandbox session's pause, fork or checkpoint capture is 'other', evicted
-- before live deployments' snapshots. A consumed one is listed only while this
-- node may still read it: a waiting fork restores it, a pause not yet uploaded
-- is a delta against it, or it is the capture a running session came from,
-- which its next pause may be a delta against. The rest (older delta bases,
-- abandoned pauses) are needed in the shared store at most.
SELECT storage_key::text AS key, (CASE WHEN stale THEN 'stale' ELSE 'live' END)::text AS use
  FROM snapshots
 WHERE storage_key LIKE 'snap/%'
UNION ALL
SELECT storage_key::text, 'other'::text
  FROM environment_branch_captures
 WHERE storage_key LIKE 'snap/%'
UNION ALL
SELECT storage_key::text, 'other'::text
  FROM environment_branch_capture_objects
 WHERE storage_key LIKE 'snap/%'
UNION ALL
SELECT storage_key::text, 'other'::text
  FROM crash_captures
 WHERE storage_key LIKE 'snap/%'
UNION ALL
SELECT mem_storage_key::text, 'other'::text
  FROM migration_admissions
 WHERE mem_storage_key LIKE 'snap/%'
UNION ALL
SELECT mem_storage_key::text, 'other'::text
  FROM migration_leases
 WHERE mem_storage_key LIKE 'snap/%'
UNION ALL
SELECT storage_key::text, (CASE WHEN state = 'deleting' THEN 'stale' ELSE 'live' END)::text
  FROM sandbox_warm_snapshots
 WHERE storage_key LIKE 'snap/%'
UNION ALL
SELECT cap.storage_key::text, 'other'::text
  FROM sandbox_session_captures cap
 WHERE cap.storage_key LIKE 'snap/%'
   AND (cap.state = 'live'
     OR EXISTS (SELECT 1 FROM sandbox_sessions f WHERE f.fork_capture_id = cap.id AND f.state IN ('queued', 'starting'))
     OR EXISTS (SELECT 1 FROM sandbox_session_captures d WHERE d.delta_base = cap.id AND d.state = 'live' AND d.uploaded_at IS NULL)
     OR (cap.purpose = 'pause' AND cap.fc_version <> ''
       AND EXISTS (SELECT 1 FROM sandbox_sessions sb WHERE sb.id = cap.session_id AND sb.state IN ('ready', 'frozen', 'pausing'))
       AND NOT EXISTS (SELECT 1 FROM sandbox_session_captures n WHERE n.session_id = cap.session_id AND n.purpose = 'pause'
         AND n.fc_version <> '' AND (n.created_at, n.id) > (cap.created_at, cap.id))));

-- name: ListRuntimeReleaseRetention :many
-- ADR-20261114182830: every runtime release, and whether a compute node must
-- keep its base cached: a deployment that is not failed or cancelled is
-- bound to it, or a runtime upgrade targets it.
SELECT r.id, r.runtime, r.architecture, r.created_at,
       (EXISTS (SELECT 1
                  FROM runtime_artifact_bindings b
                  JOIN deployments d ON d.rootfs_key = b.rootfs_key
                 WHERE b.release_id = r.id
                   AND d.status NOT IN ('failed', 'cancelled'))
        OR EXISTS (SELECT 1 FROM deployment_runtime_upgrade_targets t WHERE t.release_id = r.id)
        OR EXISTS (SELECT 1 FROM runtime_upgrade_operations o WHERE o.target_release_id = r.id))::bool AS keep
  FROM runtime_releases r;

-- name: ListLiveSnapshotLayerKeys :many
-- The app and sidecar layers of deployments with a non-stale snapshot, keyed
-- as ClaimSnapshotReplica keys them. Snapshot fan-out keeps a replica only
-- while its layers are cached too, so these share the live captures' last
-- eviction tier.
SELECT DISTINCT (CASE WHEN d.rootfs_key <> '' THEN d.rootfs_key
                      ELSE 'layers/' || d.id::text || '.ext4' END)::text AS key
  FROM snapshots sn
  JOIN deployments d ON d.id = sn.deployment_id
 WHERE NOT sn.stale
UNION
SELECT dsl.storage_key::text
  FROM deployment_sidecar_layers dsl
  JOIN snapshots sn ON sn.deployment_id = dsl.deployment_id
 WHERE NOT sn.stale
   AND dsl.storage_key <> '';

-- name: ListRetiredLayerArtifactKeys :many
-- Of keys, the layers deleted from shared storage before retired_before. Only
-- 'deleted' counts: the reference fence never lets such a key gain a consumer
-- again, while a 'retained' or 'deleting' one may still be read.
SELECT storage_key
  FROM layer_artifact_retention
 WHERE storage_key = ANY(sqlc.arg(keys)::text[])
   AND state = 'deleted'
   AND deleted_at < sqlc.arg(retired_before)::timestamptz
 ORDER BY storage_key;
