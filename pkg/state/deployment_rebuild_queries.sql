-- name: SaveDeploymentRebuild :one
INSERT INTO deployment_rebuilds (id, deployment_id, review, expires_at)
VALUES ($1, $2, $3, clock_timestamp() + interval '15 minutes')
RETURNING expires_at;

-- name: GetDeploymentRebuild :one
SELECT review, expires_at, started_at, claim_until FROM deployment_rebuilds
WHERE id = $1 AND deployment_id = $2;

-- name: ClaimDeploymentRebuild :execrows
UPDATE deployment_rebuilds
SET claim_id = sqlc.arg(claim_id), claim_until = clock_timestamp() + interval '5 minutes',
    started_at = coalesce(started_at, clock_timestamp())
WHERE id = sqlc.arg(id) AND deployment_id = sqlc.arg(deployment_id)
  AND (expires_at > clock_timestamp() OR started_at > clock_timestamp() - interval '24 hours')
  AND (claim_until IS NULL OR claim_until <= clock_timestamp());

-- name: ReleaseDeploymentRebuildClaim :exec
UPDATE deployment_rebuilds SET claim_id = NULL, claim_until = NULL
WHERE id = sqlc.arg(id) AND claim_id = sqlc.arg(claim_id);
