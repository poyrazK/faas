-- name: RecordBuildCacheEvidence :execrows
-- The detail is advisory. Update only this attempt's field and preserve
-- concurrent stage progress, dependency gates and verification evidence.
UPDATE deployments AS d
SET stage_state = jsonb_set(coalesce(d.stage_state, '{}'::jsonb), '{build_cache}', sqlc.arg(evidence)::jsonb)
FROM builds AS b
WHERE d.id = sqlc.arg(deployment_id)::uuid AND d.build_id = b.id
  AND b.deployment_id = d.id AND b.id = sqlc.arg(build_id)::uuid
  AND d.status IN ('pending', 'building')
  AND b.status = 'running' AND b.started_at = sqlc.arg(claim_started_at)::timestamptz
  AND b.cache_status = sqlc.arg(cache_status)::text;
