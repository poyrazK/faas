-- name: ListReleaseOutcomes :many
-- One row per production release that first took traffic in the window. A
-- release failed when it was rolled back, or aborted after its first traffic.
-- A canary that a newer release replaced did not fail.
SELECT a.slug, f.recorded_at AS started_at,
       LEAST(
           CASE WHEN d.rollout_state = 'aborted' AND d.rollout_aborted_at >= f.recorded_at
                 AND COALESCE(d.rollout_aborted_reason, '') NOT LIKE 'superseded by deployment %'
                THEN d.rollout_aborted_at END,
           (SELECT min(r.finished_at) FROM deployment_rollbacks r
             WHERE r.app_id = a.id AND r.from_deployment_id = d.id AND r.status = 'complete' AND r.finished_at >= f.recorded_at),
           (SELECT min(o.updated_at) FROM deployment_rollback_operations o
             WHERE o.app_id = a.id AND o.current_deployment_id = d.id AND o.status = 'complete' AND o.updated_at >= f.recorded_at)
       )::timestamptz AS failed_at
FROM apps a
JOIN deployments d ON d.app_id = a.id
JOIN deployment_first_traffic f ON f.deployment_id = d.id
WHERE a.account_id = sqlc.arg(account_id)::uuid AND a.status <> 'deleted' AND COALESCE(a.preview_of_slug, '') = ''
  AND (sqlc.narg(app_id)::uuid IS NULL OR a.id = sqlc.narg(app_id)::uuid)
  AND d.scope IN ('', 'default', 'production')
  AND f.recorded_at >= sqlc.arg(window_from)::timestamptz AND f.recorded_at < sqlc.arg(window_until)::timestamptz
ORDER BY f.recorded_at DESC, d.id
LIMIT sqlc.arg(row_limit)::int;
