-- name: InsertFunnelReleaseReview :exec
INSERT INTO funnel_release_reviews (environment_id, config_version, id, flag, report_name, created_at, snapshot)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: InsertFunnelReleaseComparisonReview :exec
INSERT INTO funnel_release_comparison_reviews (environment_id, id, release_id, report_name, created_at, snapshot)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: InsertFunnelDeploymentComparisonReview :exec
INSERT INTO funnel_release_comparison_reviews (environment_id, id, change_id, report_name, created_at, snapshot)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetFunnelReleaseReview :one
SELECT snapshot FROM funnel_release_reviews
WHERE environment_id = sqlc.arg(environment_id)::uuid AND id = sqlc.arg(id)::uuid
UNION ALL
SELECT snapshot FROM funnel_release_comparison_reviews
WHERE environment_id = sqlc.arg(environment_id)::uuid AND id = sqlc.arg(id)::uuid;

-- name: ListFunnelReleaseReviews :many
(
    SELECT id, config_version, flag, report_name, created_at,
           COALESCE(snapshot->>'kind', '')::text AS kind, ''::text AS release_id,
           ''::text AS change_id, ''::text AS app
    FROM funnel_release_reviews WHERE environment_id = sqlc.arg(environment_id)::uuid
    ORDER BY created_at DESC, id DESC LIMIT 50
)
UNION ALL
(
    SELECT id, 0::bigint AS config_version, ''::text AS flag, report_name, created_at,
           (CASE WHEN change_id IS NULL THEN 'funnel_release_comparison' ELSE 'funnel_deployment_comparison' END)::text AS kind,
           COALESCE(release_id::text, '')::text AS release_id, COALESCE(change_id::text, '')::text AS change_id,
           COALESCE(snapshot->>'app', '')::text AS app
    FROM funnel_release_comparison_reviews
    WHERE environment_id = sqlc.arg(environment_id)::uuid AND sqlc.arg(include_deployments)::boolean
    ORDER BY created_at DESC, id DESC LIMIT 50
)
ORDER BY created_at DESC, id DESC LIMIT 50;

-- name: ListDeploymentTrafficChanges :many
-- Full-traffic intervals whose predecessor on the same app and lane was a
-- different deployment (ADR-20261225220000). That leaves out an app's first
-- deploy, a canary that was given up, and the interval recording began with,
-- whose start is when recording began.
SELECT c.id::text AS id, a.slug::text AS app, c.deployment_id::text AS deployment_id,
       COALESCE(d.revision, 0)::int AS revision,
       previous.deployment_id::text AS previous_deployment_id,
       COALESCE(p.revision, 0)::int AS previous_revision,
       c.rollout_started_at, c.started_at, c.ended_at
FROM project_environments e
JOIN apps a ON a.project_id = e.project_id AND a.account_id = e.account_id
JOIN deployment_full_traffic_intervals c ON c.app_id = a.id AND c.scope = e.slug
JOIN LATERAL (
    SELECT b.deployment_id FROM deployment_full_traffic_intervals b
    WHERE b.app_id = c.app_id AND b.scope = c.scope AND b.started_at < c.started_at
    ORDER BY b.started_at DESC, b.id DESC LIMIT 1
) previous ON previous.deployment_id <> c.deployment_id
LEFT JOIN deployments d ON d.id = c.deployment_id AND d.app_id = c.app_id
LEFT JOIN deployments p ON p.id = previous.deployment_id AND p.app_id = c.app_id
WHERE e.account_id = sqlc.arg(account_id)::uuid AND e.project_id = sqlc.arg(project_id)::uuid
  AND e.slug = sqlc.arg(environment)::text AND c.started_at >= e.created_at
  AND (sqlc.narg(id)::uuid IS NULL OR c.id = sqlc.narg(id)::uuid)
  AND (sqlc.arg(app)::text = '' OR a.slug = sqlc.arg(app)::text)
  AND (sqlc.narg(deployment_id)::uuid IS NULL OR c.deployment_id = sqlc.narg(deployment_id)::uuid)
  AND (sqlc.narg(since)::timestamptz IS NULL OR c.started_at >= sqlc.narg(since)::timestamptz)
  AND (sqlc.narg(until)::timestamptz IS NULL OR c.started_at < sqlc.narg(until)::timestamptz)
ORDER BY c.started_at DESC, c.id DESC
LIMIT sqlc.arg(row_limit)::int;
