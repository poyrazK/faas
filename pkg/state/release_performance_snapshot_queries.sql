-- name: InsertReleasePerformanceSnapshot :execrows
INSERT INTO release_performance_snapshots (id, app_id, baseline_deployment_id, target_deployment_id, observed_at, evidence, evidence_status)
SELECT sqlc.arg(id)::text::uuid, baseline.app_id, baseline.id, target.id, sqlc.arg(observed_at)::timestamptz, sqlc.arg(evidence)::jsonb, sqlc.arg(evidence_status)::text
FROM deployments baseline
JOIN deployments target ON target.app_id = baseline.app_id
WHERE baseline.app_id = sqlc.arg(app_id)::text::uuid
  AND baseline.id = sqlc.arg(baseline_id)::text::uuid
  AND target.id = sqlc.arg(target_id)::text::uuid
ON CONFLICT (id) DO NOTHING;

-- name: ReadReleasePerformanceSnapshot :one
SELECT id::text AS id, baseline_deployment_id::text AS baseline_deployment_id,
       target_deployment_id::text AS target_deployment_id, observed_at, saved_at, evidence,
       capture_source, evidence_status, COALESCE(rollout_stage_id::text, '')::text AS rollout_stage_id,
       COALESCE(promotion_id::text, '')::text AS promotion_id
FROM release_performance_snapshots
WHERE app_id = sqlc.arg(app_id)::text::uuid AND id = sqlc.arg(id)::text::uuid;

-- name: ListReleasePerformanceSnapshots :many
SELECT id::text AS id, baseline_deployment_id::text AS baseline_deployment_id,
       target_deployment_id::text AS target_deployment_id, observed_at, saved_at, capture_source, evidence_status,
       COALESCE(rollout_stage_id::text, '')::text AS rollout_stage_id,
       COALESCE(promotion_id::text, '')::text AS promotion_id
FROM release_performance_snapshots s
WHERE s.app_id = sqlc.arg(app_id)::text::uuid
  AND s.target_deployment_id = sqlc.arg(target_id)::text::uuid
  AND (sqlc.arg(before_id)::text = '' OR (s.saved_at, s.id) < (
      SELECT cursor_row.saved_at, cursor_row.id FROM release_performance_snapshots cursor_row
      WHERE cursor_row.id = NULLIF(sqlc.arg(before_id)::text, '')::uuid
        AND cursor_row.app_id = s.app_id AND cursor_row.target_deployment_id = s.target_deployment_id
  ))
ORDER BY s.saved_at DESC, s.id DESC
LIMIT sqlc.arg(page_limit)::int;

-- name: HasReleasePerformanceSnapshotCursor :one
SELECT EXISTS (
    SELECT 1 FROM release_performance_snapshots
    WHERE app_id = sqlc.arg(app_id)::text::uuid
      AND target_deployment_id = sqlc.arg(target_id)::text::uuid
      AND id = sqlc.arg(before_id)::text::uuid
);

-- name: ListDueReleasePerformanceHandoffs :many
SELECT h.app_id::text AS app_id, h.target_id::text AS target_id, h.recorded_at,
       COALESCE(h.baseline_id::text, '')::text AS baseline_id
FROM deployment_direct_handoff_coverage h
WHERE h.baseline_covered AND h.target_covered
  AND h.recorded_at >= sqlc.arg(since)::timestamptz
  AND h.recorded_at <= sqlc.arg(ready_before)::timestamptz
  AND (h.recorded_at, h.target_id) > (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_id)::text::uuid)
  AND NOT EXISTS (
    SELECT 1 FROM release_performance_snapshots s
    WHERE s.app_id = h.app_id AND s.target_deployment_id = h.target_id AND s.capture_source = 'automatic_handoff'
  )
ORDER BY h.recorded_at, h.target_id
LIMIT sqlc.arg(batch_size)::int;

-- name: InsertAutomaticReleasePerformanceSnapshot :execrows
INSERT INTO release_performance_snapshots
    (id, app_id, baseline_deployment_id, target_deployment_id, observed_at, evidence, capture_source, evidence_status)
SELECT sqlc.arg(id)::text::uuid, h.app_id, h.baseline_id, h.target_id,
       sqlc.arg(observed_at)::timestamptz, sqlc.arg(evidence)::jsonb, 'automatic_handoff', sqlc.arg(evidence_status)::text
FROM deployment_direct_handoff_coverage h
WHERE h.app_id = sqlc.arg(app_id)::text::uuid
  AND h.target_id = sqlc.arg(target_id)::text::uuid
  AND h.recorded_at = sqlc.arg(handoff_at)::timestamptz
  AND h.baseline_id = sqlc.arg(baseline_id)::text::uuid
  AND h.baseline_covered AND h.target_covered
ON CONFLICT DO NOTHING;

-- name: ReadDirectReleaseHandoffCoverage :one
SELECT coalesce(baseline_covered, false)::boolean AS baseline_covered,
       coalesce(target_covered, false)::boolean AS target_covered
FROM deployment_direct_handoff_coverage
WHERE app_id = sqlc.arg(app_id)::text::uuid AND target_id = sqlc.arg(target_id)::text::uuid;

-- name: ReadAutomaticReleasePerformanceSnapshot :one
SELECT id::text AS id, evidence_status,
       COALESCE(evidence #>> '{comparison,before_after,cutover_at}', '')::text AS handoff_at
FROM release_performance_snapshots
WHERE app_id = sqlc.arg(app_id)::text::uuid AND target_deployment_id = sqlc.arg(target_id)::text::uuid
  AND capture_source = 'automatic_handoff';

-- name: ListDueReleasePerformanceRolloutStages :many
SELECT stage.id::text AS id, stage.app_id::text AS app_id, stage.baseline_id::text AS baseline_id,
       stage.target_id::text AS target_id, stage.step, stage.target_percent, stage.started_at, stage.ended_at
FROM deployment_rollout_stages stage
WHERE stage.ended_at >= sqlc.arg(since)::timestamptz
  AND stage.ended_at < sqlc.arg(ready_before)::timestamptz
  AND (stage.ended_at, stage.id) > (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_id)::text::uuid)
  AND NOT EXISTS (
    SELECT 1 FROM release_performance_snapshots saved
    WHERE saved.app_id = stage.app_id AND saved.rollout_stage_id = stage.id
  )
ORDER BY stage.ended_at, stage.id
LIMIT sqlc.arg(batch_size)::int;

-- name: InsertAutomaticRolloutStageSnapshot :execrows
INSERT INTO release_performance_snapshots
    (id, app_id, baseline_deployment_id, target_deployment_id, observed_at, evidence, capture_source, evidence_status, rollout_stage_id)
SELECT sqlc.arg(id)::text::uuid, stage.app_id, stage.baseline_id, stage.target_id,
       sqlc.arg(observed_at)::timestamptz, sqlc.arg(evidence)::jsonb,
       'automatic_rollout_stage', sqlc.arg(evidence_status)::text, stage.id
FROM deployment_rollout_stages stage
WHERE stage.app_id = sqlc.arg(app_id)::text::uuid
  AND stage.id = sqlc.arg(stage_id)::text::uuid
  AND stage.ended_at = sqlc.arg(ended_at)::timestamptz
ON CONFLICT DO NOTHING;

-- name: ListReleasePerformanceRolloutHistory :many
WITH cursor_entry AS (
    SELECT stage.started_at, stage.id FROM deployment_rollout_stages stage
    WHERE stage.app_id = sqlc.arg(app_id)::text::uuid AND stage.target_id = sqlc.arg(target_id)::text::uuid
      AND stage.id = NULLIF(sqlc.arg(after_id)::text, '')::uuid
    UNION ALL
    SELECT promotion.started_at, promotion.id FROM deployment_full_traffic_intervals promotion
    WHERE promotion.app_id = sqlc.arg(app_id)::text::uuid AND promotion.deployment_id = sqlc.arg(target_id)::text::uuid
      AND promotion.last_stage_id IS NOT NULL AND promotion.id = NULLIF(sqlc.arg(after_id)::text, '')::uuid
), entries AS (
    SELECT stage.id, stage.app_id, stage.baseline_id, stage.scope, stage.step, stage.target_percent, stage.started_at, stage.ended_at,
           NULL::uuid AS last_stage_id, NULL::timestamptz AS rollout_started_at, NULL::timestamptz AS baseline_full_started_at
    FROM deployment_rollout_stages stage
    WHERE stage.app_id = sqlc.arg(app_id)::text::uuid AND stage.target_id = sqlc.arg(target_id)::text::uuid
    UNION ALL
    SELECT p.id, p.app_id, p.baseline_id, p.scope, 0::int, 100::int, p.started_at, p.ended_at,
           p.last_stage_id, p.rollout_started_at, p.baseline_full_started_at
    FROM deployment_full_traffic_intervals p
    WHERE p.app_id = sqlc.arg(app_id)::text::uuid AND p.deployment_id = sqlc.arg(target_id)::text::uuid
      AND p.last_stage_id IS NOT NULL
)
SELECT entry.id::text AS id, COALESCE(entry.baseline_id::text, '')::text AS baseline_id, entry.scope,
       entry.step, entry.target_percent, entry.started_at, entry.ended_at,
       COALESCE(entry.last_stage_id::text, '')::text AS last_stage_id, entry.rollout_started_at, entry.baseline_full_started_at,
       COALESCE(saved.id::text, '')::text AS snapshot_id, COALESCE(saved.evidence_status, '')::text AS evidence_status
FROM entries entry
LEFT JOIN release_performance_snapshots saved ON saved.app_id = entry.app_id
  AND (saved.rollout_stage_id = entry.id AND entry.last_stage_id IS NULL
       OR saved.promotion_id = entry.id AND entry.last_stage_id IS NOT NULL)
WHERE sqlc.arg(after_id)::text = '' OR (entry.started_at, entry.id) > (SELECT started_at, id FROM cursor_entry)
ORDER BY entry.started_at, entry.id
LIMIT sqlc.arg(page_limit)::int;

-- name: HasReleasePerformanceRolloutCursor :one
SELECT EXISTS (
    SELECT 1 FROM deployment_rollout_stages
    WHERE app_id = sqlc.arg(app_id)::text::uuid AND target_id = sqlc.arg(target_id)::text::uuid
      AND id = sqlc.arg(after_id)::text::uuid
    UNION ALL
    SELECT 1 FROM deployment_full_traffic_intervals
    WHERE app_id = sqlc.arg(app_id)::text::uuid AND deployment_id = sqlc.arg(target_id)::text::uuid
      AND last_stage_id IS NOT NULL AND id = sqlc.arg(after_id)::text::uuid
);

-- name: ListDueReleasePerformancePromotions :many
SELECT p.id::text AS id, p.app_id::text AS app_id, COALESCE(p.baseline_id::text, '')::text AS baseline_id,
       p.deployment_id::text AS target_id, p.scope, COALESCE(p.last_stage_id::text, '')::text AS last_stage_id,
       p.started_at, p.ended_at, p.rollout_started_at, p.baseline_full_started_at
FROM deployment_full_traffic_intervals p
WHERE p.last_stage_id IS NOT NULL AND p.baseline_full_started_at IS NOT NULL AND p.rollout_started_at IS NOT NULL
  AND p.started_at <= sqlc.arg(ready_before)::timestamptz
  AND p.started_at >= sqlc.arg(since)::timestamptz
  AND p.baseline_full_started_at <= date_trunc('minute', p.rollout_started_at) - interval '30 minutes'
  AND p.rollout_started_at >= sqlc.arg(since)::timestamptz
  AND (p.ended_at IS NULL OR p.ended_at >= date_trunc('minute', p.started_at) + interval '30 minutes'
       + CASE WHEN p.started_at = date_trunc('minute', p.started_at) THEN interval '0 minutes' ELSE interval '1 minute' END)
  AND (p.started_at, p.id) > (sqlc.arg(after_at)::timestamptz, sqlc.arg(after_id)::text::uuid)
  AND NOT EXISTS (SELECT 1 FROM release_performance_snapshots saved WHERE saved.app_id = p.app_id AND saved.promotion_id = p.id)
ORDER BY p.started_at, p.id
LIMIT sqlc.arg(batch_size)::int;

-- name: InsertAutomaticPromotionSnapshot :execrows
INSERT INTO release_performance_snapshots
    (id, app_id, baseline_deployment_id, target_deployment_id, observed_at, evidence, capture_source, evidence_status, promotion_id)
SELECT sqlc.arg(id)::text::uuid, p.app_id, p.baseline_id, p.deployment_id,
       sqlc.arg(observed_at)::timestamptz, sqlc.arg(evidence)::jsonb, 'automatic_promotion', sqlc.arg(evidence_status)::text, p.id
FROM deployment_full_traffic_intervals p
WHERE p.app_id = sqlc.arg(app_id)::text::uuid AND p.id = sqlc.arg(promotion_id)::text::uuid
  AND p.last_stage_id IS NOT NULL
  AND p.baseline_full_started_at <= date_trunc('minute', p.rollout_started_at) - interval '30 minutes'
  AND sqlc.arg(target_until)::timestamptz = date_trunc('minute', p.started_at) + interval '30 minutes'
       + CASE WHEN p.started_at = date_trunc('minute', p.started_at) THEN interval '0 minutes' ELSE interval '1 minute' END
  AND (p.ended_at IS NULL OR p.ended_at >= sqlc.arg(target_until)::timestamptz)
ON CONFLICT DO NOTHING;

-- name: ListReleaseFullTrafficSeeds :many
SELECT d.id::text AS id, d.app_id::text AS app_id,
       (CASE WHEN d.scope IN ('', 'default') THEN 'production' ELSE d.scope END)::text AS scope
FROM deployments d
WHERE d.id > sqlc.arg(after_id)::text::uuid AND d.status = 'live' AND d.traffic_percent = 100 AND d.deleted_at IS NULL
  AND NOT EXISTS (
      SELECT 1 FROM deployment_full_traffic_intervals full_traffic WHERE full_traffic.app_id = d.app_id
        AND full_traffic.scope = CASE WHEN d.scope IN ('', 'default') THEN 'production' ELSE d.scope END
        AND full_traffic.ended_at IS NULL
  )
ORDER BY d.id
LIMIT sqlc.arg(batch_size)::int;

-- name: ObserveReleaseFullTrafficSeed :exec
SELECT refresh_deployment_rollout_stage(sqlc.arg(app_id)::text::uuid, sqlc.arg(scope)::text, false);
