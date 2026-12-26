-- name: ListReleaseOutcomes :many
-- One row per production release that first took traffic in the window.
-- deployment_first_traffic misses three kinds of traffic:
--   * an app in an active project release: the project's activation receipt
--     says when its deployment began to serve;
--   * a project canary, which serves before its release is activated and may
--     never be: its policy keeps when it shared traffic;
--   * a canary's customer stage, which serves at 0%: it starts with the rollout.
-- A release failed when traffic went back from it to an older one, or when it
-- was aborted after its first traffic. Going back to a newer release undoes a
-- rollback, so the older one did not fail. Nor did a canary that a newer
-- release replaced.
WITH releases AS (
    SELECT d.id, d.app_id, a.slug, a.project_id, d.created_at, d.rollout_state, d.rollout_aborted_at, d.rollout_aborted_reason,
           CASE WHEN d.canary_preset = 'custom' AND d.canary_stages->0->'audience' IS NOT NULL THEN d.rollout_started_at END AS customer_stage_at
    FROM apps a
    JOIN deployments d ON d.app_id = a.id
    WHERE a.id = ANY(sqlc.arg(app_ids)::uuid[]) AND a.status <> 'deleted' AND COALESCE(a.preview_of_slug, '') = ''
      AND d.scope IN ('', 'default', 'production')
), project_canaries AS (
    -- Only deployments the candidate release brought: the baseline's own
    -- served before and serve on. A canary stopped by a newer production
    -- change is 'conflicted', like one that a newer release replaced.
    SELECT releases.id AS deployment_id,
           COALESCE((c.policy->>'shared_traffic_started_at')::timestamptz, c.created_at) AS started_at,
           CASE c.status
               WHEN 'aborted' THEN CASE WHEN COALESCE(s.payload #>> '{apply,safe_release,status}', '') <> 'conflicted'
                   THEN (c.policy->>'shared_traffic_ended_at')::timestamptz END
               WHEN 'rolled_back' THEN (SELECT min(p.recorded_at) FROM project_release_activation_receipts p
                   WHERE p.previous_release_id = m.release_id AND p.previous_deployment_id = releases.id)
           END AS failed_at
    FROM releases
    JOIN project_release_members m ON m.deployment_id = releases.id
    JOIN project_release_canaries c ON c.project_id = releases.project_id AND (c.policy->>'candidate_release_id')::uuid = m.release_id
    LEFT JOIN project_submissions s ON s.account_id = c.account_id AND s.attempt_id = c.attempt_id
    WHERE NOT EXISTS (SELECT 1 FROM project_release_members b
        WHERE b.release_id = (c.policy->>'baseline_release_id')::uuid AND b.deployment_id = releases.id)
), served AS (
    SELECT f.deployment_id, f.recorded_at AS at
    FROM releases JOIN deployment_first_traffic f ON f.deployment_id = releases.id
    UNION ALL
    SELECT p.deployment_id, p.recorded_at
    FROM releases JOIN project_release_activation_receipts p ON p.deployment_id = releases.id AND p.environment = 'production'
    LEFT JOIN project_release_sets s ON s.id = p.release_id
    WHERE s.rollback_source_release_id IS NULL
    UNION ALL
    SELECT project_canaries.deployment_id, project_canaries.started_at FROM project_canaries
    UNION ALL
    SELECT releases.id, releases.customer_stage_at FROM releases WHERE releases.customer_stage_at IS NOT NULL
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
    UNION ALL
    SELECT project_canaries.deployment_id, project_canaries.failed_at, NULL::uuid
    FROM project_canaries WHERE project_canaries.failed_at IS NOT NULL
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
