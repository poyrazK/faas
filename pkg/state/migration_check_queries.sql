-- name: InsertDeploymentMigrationCheck :exec
-- A replayed deploy keeps its first check: the second would compare the
-- release with itself.
INSERT INTO deployment_migration_checks (deployment_id, baseline_id, status, policy, accepted, file_hashes, findings)
VALUES (sqlc.arg(deployment_id), sqlc.narg(baseline_id), sqlc.arg(status), sqlc.arg(policy), sqlc.arg(accepted), sqlc.arg(file_hashes), sqlc.arg(findings))
ON CONFLICT (deployment_id) DO NOTHING;

-- name: GetDeploymentMigrationCheck :one
SELECT * FROM deployment_migration_checks WHERE deployment_id = sqlc.arg(deployment_id);

-- name: CopyDeploymentMigrationCheck :exec
-- A retry deploys the original's source again.
INSERT INTO deployment_migration_checks (deployment_id, baseline_id, status, policy, accepted, file_hashes, findings)
SELECT sqlc.arg(deployment_id), c.baseline_id, c.status, c.policy, c.accepted, c.file_hashes, c.findings
FROM deployment_migration_checks c WHERE c.deployment_id = sqlc.arg(original_id)
ON CONFLICT (deployment_id) DO NOTHING;
