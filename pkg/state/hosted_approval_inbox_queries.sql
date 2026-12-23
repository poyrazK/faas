-- adr: 20261217133700
-- name: TrackHostedApproval :execrows
INSERT INTO hosted_agent_approval_threads AS existing
    (approval_id, app_id, endpoint_id, thread_id, callback_issued_ns, callback_expires_at, scope_sha256, kind)
SELECT a.id, sqlc.arg(app_id)::uuid, sqlc.arg(endpoint_id)::uuid, sqlc.arg(thread_id)::text,
       sqlc.arg(callback_issued_ns)::bigint, sqlc.arg(callback_expires_at)::timestamptz, sqlc.arg(scope_sha256)::bytea, sqlc.arg(kind)::text
  FROM agent_approval_requests a
 WHERE a.id = sqlc.arg(approval_id)::uuid AND a.key_id = sqlc.arg(key_id)::uuid
   AND a.account_id = sqlc.arg(account_id)::uuid AND a.org_id = sqlc.arg(org_id)::uuid
   AND a.category = 'production' AND a.method = sqlc.arg(method)::text AND a.path = sqlc.arg(path)::text
   AND a.body_sha256 = sqlc.arg(body_sha256)::bytea
ON CONFLICT (approval_id) DO UPDATE SET approval_id = excluded.approval_id
WHERE existing.scope_sha256 = excluded.scope_sha256 AND existing.kind = excluded.kind;

-- name: ListHostedApprovalInbox :many
SELECT a.id, t.kind, a.status, a.created_at, a.decided_at, a.expires_at
  FROM hosted_agent_approval_threads t JOIN agent_approval_requests a ON a.id = t.approval_id
 WHERE t.scope_sha256 = sqlc.arg(scope_sha256)::bytea
 ORDER BY a.created_at DESC, a.id DESC
 LIMIT sqlc.arg(page_limit)::integer OFFSET sqlc.arg(page_offset)::integer;

-- name: GetHostedApprovalInbox :one
SELECT a.id, t.kind, a.status, a.created_at, a.decided_at, a.expires_at
  FROM hosted_agent_approval_threads t JOIN agent_approval_requests a ON a.id = t.approval_id
 WHERE t.scope_sha256 = sqlc.arg(scope_sha256)::bytea AND t.approval_id = sqlc.arg(approval_id)::uuid;

-- name: RegisterHostedApprovalWatch :one
-- The first committed receipt owns delivery. An unarmed legacy reservation
-- can be replaced and an active watch keeps its original call and lease.
UPDATE hosted_agent_approval_threads AS t
   SET watch_call_id = CASE WHEN t.watch_due_at IS NULL THEN sqlc.arg(call_id)::text ELSE t.watch_call_id END,
       watch_due_at = coalesce(t.watch_due_at, sqlc.arg(now_at)::timestamptz)
 WHERE t.scope_sha256 = sqlc.arg(scope_sha256)::bytea AND t.approval_id = sqlc.arg(approval_id)::uuid
RETURNING coalesce(t.watch_call_id, '')::text AS call_id;

-- name: ClaimHostedApprovalWatches :many
WITH due AS (
    SELECT t.approval_id
      FROM hosted_agent_approval_threads t JOIN agent_approval_requests a ON a.id = t.approval_id
     WHERE t.watch_finished_at IS NULL AND t.watch_due_at <= sqlc.arg(now_at)::timestamptz
       AND (t.watch_status IS NOT NULL OR a.status <> 'pending' OR a.expires_at <= sqlc.arg(now_at)::timestamptz
            OR t.callback_expires_at <= sqlc.arg(now_at)::timestamptz)
     ORDER BY t.watch_due_at, t.approval_id
     LIMIT sqlc.arg(batch_limit)::integer FOR UPDATE OF t SKIP LOCKED
)
UPDATE hosted_agent_approval_threads AS t
   SET watch_due_at = sqlc.arg(lease_until)::timestamptz,
       watch_status = coalesce(t.watch_status, CASE
          WHEN a.status IN ('approved', 'pending') AND
               least(a.expires_at, t.callback_expires_at) <= sqlc.arg(now_at)::timestamptz THEN 'expired'
          ELSE a.status END)
  FROM due JOIN agent_approval_requests a ON a.id = due.approval_id
 WHERE t.approval_id = due.approval_id
RETURNING a.id, a.key_id, a.account_id, a.org_id, a.created_at, a.decided_at, a.expires_at,
          t.app_id, t.endpoint_id, t.thread_id, t.callback_issued_ns, t.callback_expires_at, t.kind,
          coalesce(t.watch_call_id, '')::text AS call_id, coalesce(t.watch_status, '')::text AS notice_status;

-- name: FinishHostedApprovalWatch :execrows
UPDATE hosted_agent_approval_threads AS t SET watch_finished_at = sqlc.arg(now_at)::timestamptz
 WHERE t.approval_id = sqlc.arg(approval_id)::uuid AND t.watch_call_id = sqlc.arg(call_id)::text
   AND t.watch_finished_at IS NULL;

-- name: LockAgentCallbackThread :exec
-- Orders hosted write admission against callback revocation, including the
-- first revocation of a thread with no row yet.
SELECT pg_advisory_xact_lock(hashtextextended('agent-callback-thread:' || sqlc.arg(endpoint_id)::uuid::text || ':' || sqlc.arg(thread_id)::text, 0));

-- name: TryLockAgentCallbackThread :one
SELECT pg_try_advisory_xact_lock(hashtextextended('agent-callback-thread:' || sqlc.arg(endpoint_id)::uuid::text || ':' || sqlc.arg(thread_id)::text, 0)) AS locked;

-- name: HostedApprovalCallbackLive :one
-- Run after LockAgentCallbackThread so a revocation that committed while
-- waiting is visible. Pins the enabled endpoint through the transaction.
WITH endpoint AS MATERIALIZED (
    SELECT id FROM managed_realtime_endpoints
     WHERE id = sqlc.arg(endpoint_id)::uuid AND account_id = sqlc.arg(account_id)::uuid
       AND app_id = sqlc.arg(app_id)::uuid AND enabled
       FOR SHARE
)
SELECT EXISTS (
    SELECT 1 FROM endpoint
     WHERE sqlc.arg(callback_expires_at)::timestamptz > clock_timestamp()
       AND NOT EXISTS (
           SELECT 1 FROM agent_callback_revocations
            WHERE endpoint_id = sqlc.arg(endpoint_id)::uuid AND thread_id = sqlc.arg(thread_id)::text
              AND revoked_at >= sqlc.arg(callback_issued_at)::timestamptz)
) AS live;

-- name: AgentInboxEventCallbackLive :one
-- Pins the enabled endpoint and watch key through publication. NOWAIT while
-- holding the channel and callback locks lets writers retry.
WITH live_endpoint AS MATERIALIZED (
    SELECT id FROM managed_realtime_endpoints
     WHERE id = sqlc.arg(endpoint_id)::uuid AND account_id = sqlc.arg(account_id)::uuid
       AND app_id = sqlc.arg(app_id)::uuid AND enabled
       FOR SHARE NOWAIT
), watch_key AS MATERIALIZED (
    SELECT status, revoked_at, expires_at FROM api_keys
     WHERE id = sqlc.narg(key_id)::uuid AND account_id = sqlc.arg(account_id)::uuid
       AND (org_id IS NULL OR org_id = sqlc.narg(org_id)::uuid)
       FOR SHARE NOWAIT
)
SELECT (sqlc.arg(callback_expires_at)::timestamptz > clock_timestamp()
    AND EXISTS (SELECT 1 FROM live_endpoint)
    AND NOT EXISTS (SELECT 1 FROM agent_callback_revocations
        WHERE endpoint_id = sqlc.arg(endpoint_id)::uuid AND thread_id = sqlc.arg(thread_id)::text
          AND revoked_at >= sqlc.arg(callback_issued_at)::timestamptz)
    AND (sqlc.narg(key_id)::uuid IS NULL OR EXISTS (
        SELECT 1 FROM watch_key
         WHERE status IN ('active','grace') AND revoked_at IS NULL
           AND (expires_at IS NULL OR expires_at > clock_timestamp()))))::boolean AS live;
