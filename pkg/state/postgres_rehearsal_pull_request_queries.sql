-- name: TrackPostgresRehearsalPullRequest :exec
INSERT INTO managed_postgres_rehearsal_pull_requests (app_id, binding_id, pr_number)
VALUES ($1,$2,$3)
ON CONFLICT (app_id,binding_id,pr_number) DO UPDATE
SET next_poll_at=least(managed_postgres_rehearsal_pull_requests.next_poll_at, now()),
    wake_version=managed_postgres_rehearsal_pull_requests.wake_version+1;

-- name: GetPostgresRehearsalPullRequest :one
SELECT * FROM managed_postgres_rehearsal_pull_requests
WHERE app_id=$1 AND binding_id=$2 AND pr_number=$3;

-- name: ClaimPostgresRehearsalPullRequest :one
UPDATE managed_postgres_rehearsal_pull_requests SET lease_id=$1, lease_until=now()+interval '2 minutes'
WHERE (app_id,binding_id,pr_number) = (
    SELECT app_id,binding_id,pr_number FROM managed_postgres_rehearsal_pull_requests
    WHERE next_poll_at <= now() AND (lease_until IS NULL OR lease_until < now())
    ORDER BY next_poll_at LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: SavePostgresRehearsalPullRequest :execrows
UPDATE managed_postgres_rehearsal_pull_requests
SET base_sha=sqlc.arg(base_sha), head_sha=sqlc.arg(head_sha), attempt_id=sqlc.narg(attempt_id), attempt_generation=sqlc.arg(attempt_generation), opted_in=sqlc.arg(opted_in), status=sqlc.arg(status), code=sqlc.arg(code),
    published=sqlc.arg(published), next_poll_at=CASE WHEN wake_version=sqlc.arg(observed_wake_version) THEN sqlc.narg(next_poll_at) ELSE now() END,
    lease_id=NULL, lease_until=NULL
WHERE app_id=sqlc.arg(app_id) AND binding_id=sqlc.arg(binding_id) AND pr_number=sqlc.arg(pr_number) AND lease_id=sqlc.arg(lease_id) AND lease_until > now();
