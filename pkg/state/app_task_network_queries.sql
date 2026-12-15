-- ADR-20261118070000: service-mesh caller identity of app task VMs.

-- name: RecordAppTaskNetwork :execrows
INSERT INTO app_task_networks(task_id,node_id,host_ip,lease_token)
SELECT t.id,n.id,sqlc.arg(host_ip)::text::inet,t.lease_token FROM app_tasks t
JOIN compute_nodes n ON n.id=nullif(sqlc.arg(node_id)::text,'')::uuid
 OR (sqlc.arg(node_id)::text='' AND n.name=sqlc.arg(local_name)::text)
WHERE t.id=sqlc.arg(task_id)::text::uuid AND t.lease_token=sqlc.arg(lease_token)::text::uuid
 AND t.status='restoring' AND t.lease_expires_at>clock_timestamp() AND t.cancel_requested_at IS NULL
LIMIT 1
ON CONFLICT (task_id) DO NOTHING;

-- name: RetireAppTaskNetwork :exec
UPDATE app_task_networks SET active=false WHERE task_id=sqlc.arg(task_id)::text::uuid AND active;

-- name: AppTaskCallersByHostIP :many
SELECT t.id::text AS instance_id,t.app_id::text AS app_id,t.deployment_id::text AS deployment_id
FROM app_task_networks c JOIN app_tasks t ON t.id=c.task_id JOIN compute_nodes n ON n.id=c.node_id
JOIN apps a ON a.id=t.app_id
WHERE c.active AND c.host_ip=sqlc.arg(host_ip)::text::inet AND (sqlc.arg(node_name)::text='' OR n.name=sqlc.arg(node_name)::text)
 AND t.lease_token=c.lease_token AND t.lease_expires_at>clock_timestamp() AND t.cancel_requested_at IS NULL
 AND t.status='running' AND a.status<>'deleted'
LIMIT 2;


-- name: AppTaskRedisReadOnlyByHostIP :one
-- Whether an active app task VM network at host_ip belongs to a read-only
-- `gregale redis connect` session (ADR-20261116192126 amendment 6). It
-- applies AppTaskCallersByHostIP's fences exactly: the service proxy names a
-- task VM as a caller only through a row those fences admit, so a read-only
-- caller always has the row this reads, and a retired or stale row of an
-- earlier task at a reused address never decides for the current one.
SELECT EXISTS (
 SELECT 1 FROM app_task_networks c JOIN app_tasks t ON t.id=c.task_id JOIN compute_nodes n ON n.id=c.node_id
 JOIN apps a ON a.id=t.app_id
 JOIN app_task_attach_sessions s ON s.task_id=c.task_id
 WHERE c.active AND c.host_ip=sqlc.arg(host_ip)::text::inet AND (sqlc.arg(node_name)::text='' OR n.name=sqlc.arg(node_name)::text)
  AND t.lease_token=c.lease_token AND t.lease_expires_at>clock_timestamp() AND t.cancel_requested_at IS NULL
  AND t.status='running' AND a.status<>'deleted'
  AND s.redis_read_only
)::boolean AS read_only;


-- name: AppTaskServiceAddressCallersByHostIP :many
-- Service DNS's caller lookup for app task VMs (ADR-576): the same identity
-- AppTaskCallersByHostIP gives the service proxy, with the account and the
-- task's created_at for the node readiness gate. created_at precedes the task
-- VM's namespace, so the gate stays conservative.
SELECT t.app_id::text AS app_id,a.account_id::text AS account_id,t.deployment_id::text AS deployment_id,
 t.created_at,n.service_address_ready_at
FROM app_task_networks c JOIN app_tasks t ON t.id=c.task_id JOIN compute_nodes n ON n.id=c.node_id
JOIN apps a ON a.id=t.app_id
WHERE c.active AND c.host_ip=sqlc.arg(host_ip)::text::inet AND (sqlc.arg(node_name)::text='' OR n.name=sqlc.arg(node_name)::text)
 AND t.lease_token=c.lease_token AND t.lease_expires_at>clock_timestamp() AND t.cancel_requested_at IS NULL
 AND t.status='running' AND a.status<>'deleted'
ORDER BY t.created_at,t.id
LIMIT 2;
