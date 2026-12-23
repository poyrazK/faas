-- name: InsertFunnelReleaseReview :exec
INSERT INTO funnel_release_reviews (environment_id, config_version, id, flag, report_name, created_at, snapshot)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: InsertFunnelReleaseComparisonReview :exec
INSERT INTO funnel_release_comparison_reviews (environment_id, id, release_id, report_name, created_at, snapshot)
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
           COALESCE(snapshot->>'kind', '')::text AS kind, ''::text AS release_id
    FROM funnel_release_reviews WHERE environment_id = sqlc.arg(environment_id)::uuid
    ORDER BY created_at DESC, id DESC LIMIT 50
)
UNION ALL
(
    SELECT id, 0::bigint AS config_version, ''::text AS flag, report_name, created_at,
           'funnel_release_comparison'::text AS kind, release_id::text AS release_id
    FROM funnel_release_comparison_reviews
    WHERE environment_id = sqlc.arg(environment_id)::uuid AND sqlc.arg(include_deployments)::boolean
    ORDER BY created_at DESC, id DESC LIMIT 50
)
ORDER BY created_at DESC, id DESC LIMIT 50;
