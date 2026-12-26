-- name: ListReleaseOutcomes :many
-- One row per production release that first took traffic in the window. An app
-- in an active project release has no first-traffic receipt of its own: the
-- project's activation receipt says when its deployment began to serve.
-- A release failed when traffic went back from it to an older one, or when it
-- was aborted after its first traffic. Going back to a newer release undoes a
-- rollback, so the older one did not fail. Nor did a canary that a newer
-- release replaced.
WITH releases AS (
    SELECT d.id, d.app_id, a.slug, d.created_at, d.rollout_state, d.rollout_aborted_at, d.rollout_aborted_reason
    FROM apps a
    JOIN deployments d ON d.app_id = a.id
    WHERE a.id = ANY(sqlc.arg(app_ids)::uuid[]) AND a.status <> 'deleted' AND COALESCE(a.preview_of_slug, '') = ''
      AND d.scope IN ('', 'default', 'production')
), served AS (
    SELECT f.deployment_id, f.recorded_at AS at
    FROM releases JOIN deployment_first_traffic f ON f.deployment_id = releases.id
    UNION ALL
    SELECT p.deployment_id, p.recorded_at
    FROM releases JOIN project_release_activation_receipts p ON p.deployment_id = releases.id AND p.environment = 'production'
    LEFT JOIN project_release_sets s ON s.id = p.release_id
    WHERE s.rollback_source_release_id IS NULL
), started AS (
    SELECT deployment_id, min(at) AS at FROM served GROUP BY deployment_id
), taken_back AS (
    SELECT r.from_deployment_id AS deployment_id, r.finished_at AS at, r.target_deployment_id AS target_id
    FROM deployment_rollbacks r
    WHERE r.app_id = ANY(sqlc.arg(app_ids)::uuid[]) AND r.status = 'complete'
    UNION ALL
    -- updated_at moves when the rollback is undone; the receipt keeps the time.
    SELECT o.current_deployment_id, COALESCE((o.receipt ->> 'completed_at')::timestamptz, o.updated_at), o.target_deployment_id
    FROM deployment_rollback_operations o
    WHERE o.app_id = ANY(sqlc.arg(app_ids)::uuid[]) AND o.status = 'complete'
    UNION ALL
    SELECT p.previous_deployment_id, p.recorded_at, p.deployment_id
    FROM releases JOIN project_release_activation_receipts p ON p.deployment_id = releases.id AND p.environment = 'production'
    JOIN project_release_sets s ON s.id = p.release_id AND s.rollback_source_release_id IS NOT NULL
), failed AS (
    SELECT releases.id AS deployment_id, min(t.at) AS at
    FROM taken_back t
    JOIN releases ON releases.id = t.deployment_id
    JOIN started ON started.deployment_id = releases.id AND t.at >= started.at
    LEFT JOIN deployments target ON target.id = t.target_id
    WHERE target.id IS NULL OR target.created_at < releases.created_at
    GROUP BY releases.id
)
SELECT r.id, r.slug, started.at::timestamptz AS started_at,
       LEAST(failed.at,
           CASE WHEN r.rollout_state = 'aborted' AND r.rollout_aborted_at >= started.at
                 AND COALESCE(r.rollout_aborted_reason, '') NOT LIKE 'superseded by deployment %'
                THEN r.rollout_aborted_at END)::timestamptz AS failed_at
FROM started
JOIN releases r ON r.id = started.deployment_id
LEFT JOIN failed ON failed.deployment_id = r.id
WHERE started.at >= sqlc.arg(window_from)::timestamptz AND started.at < sqlc.arg(window_until)::timestamptz
ORDER BY started.at DESC, r.id
LIMIT sqlc.arg(row_limit)::int;
