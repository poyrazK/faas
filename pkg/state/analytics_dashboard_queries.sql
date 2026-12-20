-- name: CreateAnalyticsDashboard :one
INSERT INTO analytics_dashboards (environment_id, name)
SELECT sqlc.arg(environment_id)::uuid, sqlc.arg(name)::text
WHERE (SELECT count(*) FROM analytics_dashboards WHERE environment_id = sqlc.arg(environment_id)::uuid) < sqlc.arg(max_dashboards)::int
RETURNING *;

-- name: ListAnalyticsDashboards :many
SELECT * FROM analytics_dashboards
WHERE environment_id = sqlc.arg(environment_id)::uuid
ORDER BY name COLLATE "C", id;

-- name: GetAnalyticsDashboard :one
SELECT * FROM analytics_dashboards
WHERE environment_id = sqlc.arg(environment_id)::uuid AND id = sqlc.arg(id)::uuid;

-- name: UpdateAnalyticsDashboard :one
UPDATE analytics_dashboards
SET report_keys = sqlc.arg(report_keys)::text[], name = sqlc.arg(name)::text, revision = revision + 1
WHERE environment_id = sqlc.arg(environment_id)::uuid
  AND id = sqlc.arg(id)::uuid AND revision = sqlc.arg(revision)::int
RETURNING *;

-- name: DeleteAnalyticsDashboard :execrows
DELETE FROM analytics_dashboards
WHERE environment_id = sqlc.arg(environment_id)::uuid AND id = sqlc.arg(id)::uuid;
