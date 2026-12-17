-- name: Bind :one
INSERT INTO agent_mcp_bindings (account_id,connection_id,endpoint_id,binding_sha256,tools)
VALUES ($1,$2,$3,$4,$5)
ON CONFLICT (account_id,connection_id) DO UPDATE SET tools=EXCLUDED.tools
WHERE agent_mcp_bindings.endpoint_id=EXCLUDED.endpoint_id
AND agent_mcp_bindings.binding_sha256=EXCLUDED.binding_sha256 AND agent_mcp_bindings.tools=EXCLUDED.tools
RETURNING *;

-- name: Binding :one
SELECT * FROM agent_mcp_bindings WHERE account_id=$1 AND connection_id=$2 AND endpoint_id=$3;

-- name: ListBindings :many
SELECT * FROM agent_mcp_bindings WHERE account_id=$1 AND endpoint_id=$2 AND connection_id>$3
ORDER BY connection_id LIMIT $4;

-- name: Action :one
SELECT * FROM agent_mcp_actions WHERE account_id=$1 AND id=$2;

-- name: ExpireActionDispatch :one
UPDATE agent_mcp_actions SET status='unknown'
WHERE account_id=$1 AND id=$2 AND status='dispatching'
AND decided_at + make_interval(secs => sqlc.arg(dispatch_seconds)::integer) <= clock_timestamp()
RETURNING *;

-- name: Replay :one
SELECT * FROM agent_mcp_actions WHERE account_id=$1 AND request_key=$2;

-- name: Pending :many
SELECT * FROM agent_mcp_actions WHERE account_id=$1 AND status='pending' AND expires_at>clock_timestamp()
ORDER BY created_at LIMIT $2;

-- name: LockCapacity :exec
SELECT pg_advisory_xact_lock(hashtextextended('agent_mcp_actions:' || sqlc.arg(owner)::text,0));

-- name: Cleanup :exec
DELETE FROM agent_mcp_actions WHERE account_id=$1 AND created_at < now() - interval '7 days';

-- name: Usage :one
SELECT count(*)::int AS daily, (count(*) FILTER (WHERE status='pending' AND expires_at>now()))::int AS pending
FROM agent_mcp_actions WHERE account_id=$1 AND created_at>now()-interval '1 day';

-- name: Propose :one
INSERT INTO agent_mcp_actions (account_id,id,connection_id,request_key,request_sha256,sealed_request,expires_at)
VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING *;

-- name: Decide :one
UPDATE agent_mcp_actions SET status=sqlc.arg(decision)::text,decided_at=clock_timestamp()
WHERE account_id=$1 AND id=$2 AND request_sha256=$3 AND status='pending'
AND sqlc.arg(decision)::text IN ('denied','dispatching') AND expires_at>clock_timestamp()
RETURNING *;

-- name: DispatchRemainingNanos :one
-- The proposal expiry already includes the callback cutoff. Apply it to
-- the provider call without cutting short an in-progress OAuth token refresh.
SELECT floor(extract(epoch FROM
    (least(decided_at + make_interval(secs => sqlc.arg(dispatch_seconds)::integer),
           CASE WHEN sqlc.arg(limit_to_proposal)::boolean THEN expires_at ELSE 'infinity'::timestamptz END)
     - clock_timestamp())
) * 1000000000)::bigint AS remaining_nanos
FROM agent_mcp_actions WHERE account_id=$1 AND id=$2 AND status='dispatching';

-- name: Finish :execrows
UPDATE agent_mcp_actions SET status=$3,sealed_result=$4 WHERE account_id=$1 AND id=$2 AND status='dispatching'
AND decided_at + make_interval(secs => sqlc.arg(dispatch_seconds)::integer) > clock_timestamp()
AND $3 IN ('failed','completed','tool_error','unknown');

-- name: RegisterNotification :exec
UPDATE agent_mcp_actions SET notify_after=now()
WHERE account_id=$1 AND id=$2 AND notify_after IS NULL;

-- name: ClaimNotifications :many
WITH due AS (
    SELECT a.account_id,a.id FROM agent_mcp_actions a
    WHERE a.notify_after<=now()
      AND (a.status<>'pending' OR a.expires_at<=now())
      AND (a.status<>'dispatching' OR a.decided_at + make_interval(secs => sqlc.arg(dispatch_seconds)::integer) <= now())
    ORDER BY a.notify_after, a.id LIMIT 16 FOR UPDATE SKIP LOCKED
)
UPDATE agent_mcp_actions AS target
SET notify_after=now()+interval '30 seconds',
    status=CASE WHEN target.status='dispatching' THEN 'unknown' ELSE target.status END
FROM due WHERE target.account_id=due.account_id AND target.id=due.id
RETURNING target.*;

-- name: CompleteNotification :exec
UPDATE agent_mcp_actions SET notify_after='infinity'::timestamptz
WHERE account_id=$1 AND id=$2;
