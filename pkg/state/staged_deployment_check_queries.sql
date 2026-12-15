-- name: ReadStagedDeploymentCheckProviderID :one
SELECT g.github_deployment_id
FROM github_deployments g JOIN deployments d ON d.id = g.deployment_id
WHERE d.id = sqlc.arg(deployment_id)::uuid AND d.app_id = sqlc.arg(app_id)::uuid
  AND d.deleted_at IS NULL AND d.stage_state #>> '{staged_github_check,deployment_scoped}' = 'true';

-- name: SaveStagedDeploymentCheckGrant :execrows
WITH target AS (
    SELECT d.id FROM deployments d
    JOIN apps a ON a.id = d.app_id
    JOIN github_deployments g ON g.deployment_id = d.id
    WHERE d.id = sqlc.arg(deployment_id)::uuid AND d.app_id = sqlc.arg(app_id)::uuid
      AND g.github_deployment_id = sqlc.arg(github_deployment_id)::bigint
      AND d.kind = 'github' AND d.scope = 'default' AND d.status = 'live' AND d.traffic_percent = 0
      AND d.deleted_at IS NULL AND a.deleted_at IS NULL AND a.preview_of_slug IS NULL
      AND d.stage_state #>> '{staged_github_check,deployment_scoped}' = 'true'
      AND NOT EXISTS (
          SELECT 1 FROM deployments newer
          WHERE newer.app_id = d.app_id AND newer.scope = d.scope AND newer.deleted_at IS NULL
            AND (newer.created_at, newer.id) > (d.created_at, d.id)
      )
    FOR UPDATE OF d
)
INSERT INTO staged_deployment_check_grants (deployment_id, run_id, run_attempt, job_id, token_digest, expires_at)
SELECT target.id, sqlc.arg(run_id)::bigint, sqlc.arg(run_attempt)::bigint, sqlc.arg(job_id)::bigint,
       sqlc.arg(token_digest)::text, sqlc.arg(expires_at)::timestamptz FROM target
ON CONFLICT (deployment_id, run_id, run_attempt) DO UPDATE
SET token_digest = excluded.token_digest, expires_at = excluded.expires_at
WHERE staged_deployment_check_grants.job_id = excluded.job_id;

-- name: HasStagedDeploymentCheckGrant :one
SELECT EXISTS (
    SELECT 1 FROM staged_deployment_check_grants
    WHERE deployment_id = sqlc.arg(deployment_id)::uuid AND run_id = sqlc.arg(run_id)::bigint
      AND run_attempt = sqlc.arg(run_attempt)::bigint AND job_id = sqlc.arg(job_id)::bigint
);
