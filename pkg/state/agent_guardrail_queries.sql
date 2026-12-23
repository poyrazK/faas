-- name: GetAgentConnectionLimits :one
-- ADR-20261213183141 §5: the caps a person set for one agent connection.
SELECT key_id, account_id, sandboxes, run_sandboxes, writes_per_minute, updated_at
FROM agent_connection_limits
WHERE key_id = sqlc.arg(key_id)::uuid;

-- name: UpsertAgentConnectionLimits :exec
-- §5: replaces a connection's caps; NULL keeps the plan default.
INSERT INTO agent_connection_limits (key_id, account_id, sandboxes, run_sandboxes, writes_per_minute, updated_at)
VALUES (sqlc.arg(key_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.narg(sandboxes)::int, sqlc.narg(run_sandboxes)::int,
        sqlc.narg(writes_per_minute)::int, now())
ON CONFLICT (key_id) DO UPDATE
SET sandboxes = EXCLUDED.sandboxes, run_sandboxes = EXCLUDED.run_sandboxes,
    writes_per_minute = EXCLUDED.writes_per_minute, updated_at = now();

-- name: DeleteAgentConnectionLimits :exec
-- §5: every cap back to the plan default.
DELETE FROM agent_connection_limits WHERE key_id = sqlc.arg(key_id)::uuid;

-- name: GetAgentConnectionPause :one
-- §4: the connection's pause, if it has not ended.
SELECT key_id, account_id, paused_at, paused_until, failures, last_method, last_path, last_status
FROM agent_connection_pauses
WHERE key_id = sqlc.arg(key_id)::uuid AND paused_until > now();

-- name: UpsertAgentConnectionPause :one
-- §4: pauses a connection, or extends its pause. notified_at survives a new
-- pause, so the notification cooldown spans pauses; the query reports
-- whether this pause should notify, and stamps it.
INSERT INTO agent_connection_pauses (key_id, account_id, paused_at, paused_until, failures, last_method, last_path, last_status, notified_at)
VALUES (sqlc.arg(key_id)::uuid, sqlc.arg(account_id)::uuid, now(), sqlc.arg(paused_until)::timestamptz,
        sqlc.arg(failures)::int, sqlc.arg(last_method)::text, sqlc.arg(last_path)::text, sqlc.arg(last_status)::int, now())
ON CONFLICT (key_id) DO UPDATE
SET paused_at = now(), paused_until = EXCLUDED.paused_until, failures = EXCLUDED.failures,
    last_method = EXCLUDED.last_method, last_path = EXCLUDED.last_path, last_status = EXCLUDED.last_status,
    notified_at = CASE
        WHEN agent_connection_pauses.notified_at IS NULL
          OR agent_connection_pauses.notified_at < now() - sqlc.arg(notify_cooldown_seconds)::int * interval '1 second'
        THEN now() ELSE agent_connection_pauses.notified_at END
RETURNING (notified_at = now())::boolean AS notify;

-- name: EndAgentConnectionPause :execrows
-- §5: a person ends a pause early; the row stays for the notify cooldown.
UPDATE agent_connection_pauses SET paused_until = paused_at + interval '1 microsecond'
WHERE key_id = sqlc.arg(key_id)::uuid AND paused_until > now();

-- name: InsertAgentPauseNotification :exec
-- §4: one email about one pause; meterd sends it.
INSERT INTO agent_pause_notifications (key_id, account_id, agent_name, paused_until, failures, last_method, last_path, last_status)
VALUES (sqlc.arg(key_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(agent_name)::text, sqlc.arg(paused_until)::timestamptz,
        sqlc.arg(failures)::int, sqlc.arg(last_method)::text, sqlc.arg(last_path)::text, sqlc.arg(last_status)::int);

-- name: InsertAgentPauseWebhookDeliveries :execrows
-- §4: one agent.connection.paused delivery per enabled account receiver
-- subscribed to it; the ADR-076 dispatcher signs, sends and retries it.
INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
SELECT w.id, NULL, w.account_id, 'agent.connection.paused', sqlc.arg(payload)::jsonb, sqlc.arg(source_event_id)::uuid
  FROM app_webhooks w
 WHERE w.account_id = sqlc.arg(account_id)::uuid AND w.scope = 'account' AND w.enabled
   AND 'agent.connection.paused' = ANY(w.event_filter)
ON CONFLICT DO NOTHING;

-- name: ClaimAgentPauseNotifications :many
-- §4: meterd leases due notifications; a lapsed lease makes a row due again.
UPDATE agent_pause_notifications n
SET lease_until = now() + sqlc.arg(lease_seconds)::int * interval '1 second'
WHERE n.id IN (
    SELECT c.id FROM agent_pause_notifications c
    WHERE c.state = 'pending' AND c.available_at <= now()
      AND (c.lease_until IS NULL OR c.lease_until < now())
    ORDER BY c.available_at
    LIMIT sqlc.arg(max_rows)::int
    FOR UPDATE SKIP LOCKED
)
RETURNING n.id, n.key_id, n.account_id, n.agent_name, n.paused_until, n.failures, n.last_method, n.last_path,
          n.last_status, n.attempts;

-- name: FinishAgentPauseNotification :exec
-- §4: records a notification's outcome; pending with a later available_at
-- retries it.
UPDATE agent_pause_notifications
SET state = sqlc.arg(state)::text, attempts = attempts + 1, lease_until = NULL,
    available_at = sqlc.arg(available_at)::timestamptz
WHERE id = sqlc.arg(id)::uuid;

-- name: ListAgentRunTokenIDs :many
-- §2: every run token of the keyless CI run this token belongs to: same
-- agent key, same GitHub Actions run (ADR-20261211105719 amendment 2). A
-- token with no recorded run is its own run.
SELECT t.id::text AS id
FROM oidc_exchanged_tokens t
JOIN oidc_exchanged_tokens me ON me.id = sqlc.arg(token_id)::uuid
WHERE t.agent_key_id = me.agent_key_id
  AND (t.id = me.id OR (me.agent_run IS NOT NULL AND t.agent_run -> 'run_id' = me.agent_run -> 'run_id'))
LIMIT 1000;
