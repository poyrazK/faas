-- name: LockReleaseEventRoutingReceiptWatchAccount :exec
SELECT pg_advisory_xact_lock(hashtextextended('release-event-receipt-watch:' || sqlc.arg(account_id)::uuid::text,0));

-- name: ReadReleaseEventRoutingReceiptWatch :one
SELECT * FROM release_event_routing_receipt_watches
WHERE account_id=sqlc.arg(account_id)::uuid AND incident_id=sqlc.arg(incident_id)::uuid
    AND event_source=sqlc.arg(event_source)::text AND event_id=sqlc.arg(event_id)::text
    AND accepted_at=sqlc.arg(accepted_at)::timestamptz;

-- name: ReadEligibleReleaseEventRoutingReceiptWatch :one
SELECT * FROM release_event_routing_receipt_watches
WHERE id=sqlc.arg(id)::uuid AND account_id=sqlc.arg(account_id)::uuid
    AND incident_id=sqlc.arg(incident_id)::uuid AND status='eligible_for_recovery';

-- name: ReadWatchedReleaseEventRoutingRecovery :one
SELECT j.id AS job_id, i.state, i.attempts, i.failure_code,
    EXISTS(SELECT 1 FROM event_fanout_outbox o WHERE o.id=i.outbox_id AND o.account_id=j.account_id
        AND o.source=i.event_source AND o.event_id=i.event_id AND o.created_at=i.accepted_at) AS receipt_available
FROM release_event_routing_recoveries r
JOIN event_replay_jobs j ON j.id=r.job_id
JOIN event_replay_job_items i ON i.job_id=j.id AND i.outbox_id=sqlc.arg(outbox_id)::bigint
WHERE r.incident_id=sqlc.arg(incident_id)::uuid AND j.release_event_window_id=sqlc.arg(window_id)::uuid
    AND j.account_id=sqlc.arg(account_id)::uuid AND j.app_id=sqlc.arg(subscriber_app_id)::uuid
    AND i.event_source=sqlc.arg(event_source)::text AND i.event_id=sqlc.arg(event_id)::text
    AND i.accepted_at=sqlc.arg(accepted_at)::timestamptz
ORDER BY j.created_at DESC,j.id DESC LIMIT 1;

-- name: CountActiveReleaseEventRoutingReceiptWatches :one
SELECT count(*) FROM release_event_routing_receipt_watches WHERE account_id=$1 AND status='watching';

-- name: StartReleaseEventRoutingReceiptWatch :one
INSERT INTO release_event_routing_receipt_watches(incident_id,account_id,outbox_id,event_source,event_id,accepted_at)
VALUES ($1,$2,$3,$4,$5,$6) RETURNING *;

-- name: DueReleaseEventRoutingReceiptWatches :many
SELECT id FROM release_event_routing_receipt_watches
WHERE status='watching' AND next_check_at<=now() ORDER BY next_check_at,id LIMIT $1;

-- name: LockDueReleaseEventRoutingReceiptWatch :one
SELECT w.*, r.deployment_id, r.app_id, a.account_id AS publisher_account_id, a.status AS publisher_status
FROM release_event_routing_receipt_watches w
JOIN release_event_routing_incidents i ON i.id=w.incident_id
JOIN release_event_windows r ON r.id=i.window_id
JOIN apps a ON a.id=r.app_id
WHERE w.id=$1 AND w.status='watching' AND w.next_check_at<=now()
FOR UPDATE OF w SKIP LOCKED;

-- name: DeferReleaseEventRoutingReceiptWatch :exec
UPDATE release_event_routing_receipt_watches
SET next_check_at=clock_timestamp()+make_interval(secs => sqlc.arg(delay_seconds)::integer)
WHERE id=sqlc.arg(id)::uuid AND status='watching';

-- name: FinishReleaseEventRoutingReceiptWatch :one
UPDATE release_event_routing_receipt_watches
SET status=sqlc.arg(status)::text, finished_at=clock_timestamp()
WHERE id=sqlc.arg(id)::uuid AND status='watching'
RETURNING *;

-- name: ListReleaseEventRoutingReceiptWatches :many
SELECT w.* FROM release_event_windows r
JOIN release_event_routing_incidents i ON i.window_id=r.id
JOIN release_event_routing_receipt_watches w ON w.incident_id=i.id
WHERE r.deployment_id=sqlc.arg(deployment_id)::uuid AND r.app_id=sqlc.arg(app_id)::uuid
    AND w.account_id=sqlc.arg(account_id)::uuid
ORDER BY (w.status='watching') DESC,coalesce(w.finished_at,w.started_at) DESC,w.id DESC LIMIT sqlc.arg(page_limit)::int;

-- name: ClaimReleaseEventRoutingRecoveryNotice :one
WITH legacy_outcome AS (
    SELECT n.job_id,n.outbox_id,n.watch_id,'handler'::text AS stage,coalesce(e.terminal_state,'')::text AS outcome,
        ''::text AS routing_reason,coalesce(e.attempts,0)::integer AS attempts,e.completed_at,e.recorded_at,true AS legacy
    FROM release_event_routing_recovery_notices n
    JOIN release_event_recovery_executions e ON e.job_id=n.job_id AND e.outbox_id=n.outbox_id
    ORDER BY n.queued_at,n.job_id,n.outbox_id LIMIT 1 FOR UPDATE OF n SKIP LOCKED
), current_outcome AS (
    SELECT o.job_id,o.outbox_id,o.watch_id,o.stage,o.outcome,o.routing_reason,o.attempts,o.completed_at,o.recorded_at,false AS legacy
    FROM release_event_routing_recovery_outcomes o WHERE o.processed_at IS NULL AND NOT EXISTS (SELECT 1 FROM legacy_outcome)
    ORDER BY o.recorded_at,o.job_id,o.outbox_id LIMIT 1 FOR UPDATE OF o SKIP LOCKED
), due AS (
    SELECT * FROM current_outcome UNION ALL SELECT * FROM legacy_outcome
)
SELECT due.job_id,due.outbox_id,due.watch_id,w.incident_id,w.account_id,win.deployment_id,win.app_id,
    i.event_source,i.event_id,i.accepted_at,due.stage,due.outcome,due.routing_reason,due.attempts,due.completed_at,due.recorded_at,due.legacy,
    coalesce(p.account_id=w.account_id AND p.status<>'deleted' AND s.account_id=w.account_id
        AND s.status<>'deleted' AND s.org_id IS NOT DISTINCT FROM p.org_id AND j.account_id=w.account_id
        AND source.app_id=j.app_id AND j.release_event_window_id=win.id AND w.status='eligible_for_recovery'
        AND w.outbox_id=i.outbox_id AND w.event_source=i.event_source AND w.event_id=i.event_id
        AND w.accepted_at=i.accepted_at AND due.recorded_at IS NOT NULL,false)::boolean AS should_notify
FROM due
JOIN release_event_routing_receipt_watches w ON w.id=due.watch_id
JOIN release_event_routing_incidents incident ON incident.id=w.incident_id
JOIN release_event_windows win ON win.id=incident.window_id
JOIN event_replay_jobs j ON j.id=due.job_id
JOIN event_replay_job_items i ON i.job_id=j.id AND i.outbox_id=due.outbox_id
LEFT JOIN apps p ON p.id=win.app_id
LEFT JOIN apps s ON s.id=j.app_id
LEFT JOIN release_event_handler_check_subscribers tested ON tested.deployment_id=win.deployment_id
LEFT JOIN deployments source ON source.id=tested.source_deployment_id;

-- name: ConsumeReleaseEventRoutingRecoveryNotice :exec
DELETE FROM release_event_routing_recovery_notices WHERE job_id=$1 AND outbox_id=$2;

-- name: MarkReleaseEventRoutingRecoveryOutcomeProcessed :exec
UPDATE release_event_routing_recovery_outcomes SET processed_at=clock_timestamp()
WHERE job_id=$1 AND outbox_id=$2 AND processed_at IS NULL;
