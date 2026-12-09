-- name: SavePostgresMigrationTraffic :exec
INSERT INTO managed_postgres_migration_traffic_results (app_id, run_id, result)
SELECT r.app_id, r.run_id, sqlc.arg(result)
FROM managed_postgres_migration_rehearsals r
WHERE r.app_id = sqlc.arg(app_id) AND r.run_id = sqlc.arg(run_id)
  AND r.status = 'running' AND r.expires_at > now()
FOR SHARE OF r
ON CONFLICT (app_id, run_id) DO NOTHING;

-- name: GetPostgresMigrationTraffic :one
SELECT result FROM managed_postgres_migration_traffic_results
WHERE app_id = sqlc.arg(app_id) AND run_id = sqlc.arg(run_id);

-- name: GetPostgresRehearsalPRTrafficSetup :one
SELECT setup FROM managed_postgres_rehearsal_pr_traffic_setup
WHERE app_id = sqlc.arg(app_id) AND binding_id = sqlc.arg(binding_id) AND pr_number = sqlc.arg(pr_number)
  AND base_sha = sqlc.arg(base_sha) AND head_sha = sqlc.arg(head_sha) AND app_root = sqlc.arg(app_root);

-- name: SavePostgresRehearsalPRTrafficSetup :exec
INSERT INTO managed_postgres_rehearsal_pr_traffic_setup
    (app_id, binding_id, pr_number, base_sha, head_sha, app_root, setup)
SELECT p.app_id, p.binding_id, p.pr_number, p.base_sha, p.head_sha, sqlc.arg(app_root), sqlc.arg(setup)
FROM managed_postgres_rehearsal_pull_requests p
WHERE p.app_id = sqlc.arg(app_id) AND p.binding_id = sqlc.arg(binding_id) AND p.pr_number = sqlc.arg(pr_number)
  AND p.base_sha = sqlc.arg(base_sha) AND p.head_sha = sqlc.arg(head_sha)
  AND p.lease_id = sqlc.arg(lease_id) AND p.lease_until > now()
FOR SHARE OF p
ON CONFLICT (app_id, binding_id, pr_number) DO UPDATE
SET base_sha = EXCLUDED.base_sha, head_sha = EXCLUDED.head_sha, app_root = EXCLUDED.app_root, setup = EXCLUDED.setup;
