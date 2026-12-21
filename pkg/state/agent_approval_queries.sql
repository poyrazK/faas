-- name: InsertAPIKeyApprovalCategories :exec
-- ADR-20261104140058: the categories a key must have approved; set once, when it is minted.
INSERT INTO api_key_approval_categories (key_id, categories)
VALUES (sqlc.arg(key_id)::uuid, sqlc.arg(categories)::text[]);

-- name: GetAPIKeyApprovalCategories :one
SELECT categories FROM api_key_approval_categories WHERE key_id = sqlc.arg(key_id)::uuid;

-- name: FindPendingAgentApproval :one
-- An undecided, unexpired request with the same binding, so a retried
-- request reuses its review link.
SELECT id, expires_at FROM agent_approval_requests
WHERE key_id = sqlc.arg(key_id)::uuid
  AND method = sqlc.arg(method)
  AND path = sqlc.arg(path)
  AND body_sha256 IS NOT DISTINCT FROM sqlc.narg(body_sha256)::bytea
  AND status = 'pending'
  AND expires_at > now()
ORDER BY created_at DESC
LIMIT 1;

-- name: CountPendingAgentApprovals :one
SELECT count(*)::int FROM agent_approval_requests
WHERE key_id = sqlc.arg(key_id)::uuid AND status = 'pending' AND expires_at > now();

-- name: PruneAgentApprovals :exec
-- Requests of the key that expired a week ago or more.
DELETE FROM agent_approval_requests
WHERE key_id = sqlc.arg(key_id)::uuid AND expires_at < now() - interval '7 days';

-- name: InsertAgentApproval :exec
INSERT INTO agent_approval_requests (id, key_id, account_id, org_id, category, method, path, body_sha256, expires_at, reason,
                                     budget_cost_millicents, comparison_advance)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(key_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.arg(org_id)::uuid,
        sqlc.arg(category), sqlc.arg(method), sqlc.arg(path), sqlc.narg(body_sha256)::bytea, sqlc.arg(expires_at),
        sqlc.narg(reason), sqlc.narg(budget_cost_millicents)::bigint, sqlc.narg(comparison_advance)::jsonb);

-- name: ConsumeAgentApproval :one
-- Uses one approved, unexpired request with the same binding, in the same
-- statement that finds it, so one approval allows exactly one request.
UPDATE agent_approval_requests
SET status = 'consumed', consumed_at = now()
WHERE id = (
    SELECT a.id FROM agent_approval_requests a
    WHERE a.key_id = sqlc.arg(key_id)::uuid
      AND a.method = sqlc.arg(method)
      AND a.path = sqlc.arg(path)
      AND a.body_sha256 IS NOT DISTINCT FROM sqlc.narg(body_sha256)::bytea
      AND a.status = 'approved'
      AND a.expires_at > now()
    ORDER BY a.decided_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING id;

-- name: LockLiveHostedApprovalKey :one
-- Hold the key stable through the approval's committed effect. Evaluate
-- expiry after acquiring the lock, since a key update can delay admission.
WITH locked AS MATERIALIZED (
    SELECT id, status, revoked_at, expires_at FROM api_keys
    WHERE id = sqlc.arg(key_id)::uuid AND account_id = sqlc.arg(account_id)::uuid
      AND (org_id IS NULL OR org_id = sqlc.arg(org_id)::uuid)
    FOR SHARE
)
SELECT id FROM locked WHERE status IN ('active','grace') AND revoked_at IS NULL
  AND (expires_at IS NULL OR expires_at > clock_timestamp());

-- name: HostedApprovalDispatchAllowed :one
-- All authority predicates share a statement snapshot taken at dispatch.
SELECT EXISTS (
    SELECT 1
    FROM managed_realtime_endpoints e
    JOIN accounts owner ON owner.id = e.account_id
    JOIN api_keys k ON k.account_id = e.account_id
    WHERE e.id = sqlc.arg(endpoint_id)::uuid AND e.account_id = sqlc.arg(account_id)::uuid
      AND owner.status IN ('active', 'past_due') AND owner.abuse_hold_at IS NULL
      AND e.app_id = sqlc.arg(app_id)::uuid AND e.enabled
      AND k.id = sqlc.arg(key_id)::uuid AND (k.org_id IS NULL OR k.org_id = sqlc.arg(org_id)::uuid)
      AND k.status IN ('active', 'grace') AND k.revoked_at IS NULL
      AND (k.expires_at IS NULL OR k.expires_at > clock_timestamp())
      AND sqlc.arg(callback_expires_at)::timestamptz > clock_timestamp()
      AND NOT EXISTS (
          SELECT 1 FROM agent_callback_revocations r
          WHERE r.endpoint_id = e.id AND r.thread_id = sqlc.arg(thread_id)::text
            AND r.revoked_at >= sqlc.arg(callback_issued_at)::timestamptz
      )
);

-- name: ConsumeLiveHostedApproval :execrows
-- Evaluate expiries after taking the approval lock. The caller already holds
-- the key row and the callback thread stable through commit.
WITH locked AS MATERIALIZED (
    SELECT id, key_id, expires_at FROM agent_approval_requests
    WHERE id=sqlc.arg(approval_id)::uuid AND status='approved'
    -- Wait, don't skip: a brief lock elsewhere (decision page, sweep) must
    -- not report a live approval as missing. A racing consume commits
    -- first, and the recheck then sees it consumed.
    FOR UPDATE
)
UPDATE agent_approval_requests a
SET status='consumed', consumed_at=clock_timestamp()
FROM locked l JOIN api_keys k ON k.id=l.key_id
WHERE a.id=l.id AND l.expires_at > clock_timestamp()
  AND (k.expires_at IS NULL OR k.expires_at > clock_timestamp())
  AND sqlc.arg(callback_expires_at)::timestamptz > clock_timestamp();

-- name: GetAgentApproval :one
SELECT id, key_id, account_id, org_id, category, method, path, body_sha256, status, decided_by,
       created_at, decided_at, consumed_at, expires_at, decision_note, reason, budget_cost_millicents, comparison_advance,
       comparison_execution_status, comparison_execution_lease_until, comparison_execution_audit_id, comparison_execution_code
FROM agent_approval_requests WHERE id = sqlc.arg(id)::uuid;

-- name: LockPendingAgentApprovalForDecision :one
-- Serialize an approval decision with a retry populating its review evidence.
SELECT id, key_id, account_id, org_id, category, method, path, body_sha256, status, decided_by,
       created_at, decided_at, consumed_at, expires_at, decision_note, reason, budget_cost_millicents, comparison_advance,
       comparison_execution_status, comparison_execution_lease_until, comparison_execution_audit_id, comparison_execution_code
FROM agent_approval_requests
WHERE id = sqlc.arg(id)::uuid AND status = 'pending' AND expires_at > now()
FOR UPDATE;

-- name: ListAgentApprovalsForKey :many
SELECT id, key_id, account_id, org_id, category, method, path, body_sha256, status, decided_by,
       created_at, decided_at, consumed_at, expires_at, decision_note, reason, budget_cost_millicents, comparison_advance,
       comparison_execution_status, comparison_execution_lease_until, comparison_execution_audit_id, comparison_execution_code
FROM agent_approval_requests
WHERE key_id = sqlc.arg(key_id)::uuid
ORDER BY created_at DESC
LIMIT sqlc.arg(max_rows)::int;

-- name: ListPendingAgentApprovals :many
-- Undecided requests of agents the account connected, or of agents acting in
-- the organizations given (those the account owns or administers).
SELECT id, key_id, account_id, org_id, category, method, path, body_sha256, status, decided_by,
       created_at, decided_at, consumed_at, expires_at, decision_note, reason, budget_cost_millicents, comparison_advance,
       comparison_execution_status, comparison_execution_lease_until, comparison_execution_audit_id, comparison_execution_code
FROM agent_approval_requests
WHERE status = 'pending' AND expires_at > now()
  AND (account_id = sqlc.arg(account_id)::uuid OR org_id = ANY(sqlc.arg(org_ids)::uuid[]))
ORDER BY created_at DESC
LIMIT sqlc.arg(max_rows)::int;

-- name: AgentApprovalUsedWithin :one
-- ADR-20261111150000: the key's approval with the same binding that was first
-- used within the window, newest use first. A windowed rule lets it cover
-- the same request again until the window closes.
SELECT id FROM agent_approval_requests
WHERE key_id = sqlc.arg(key_id)::uuid
  AND method = sqlc.arg(method)
  AND path = sqlc.arg(path)
  AND body_sha256 IS NOT DISTINCT FROM sqlc.narg(body_sha256)::bytea
  AND status = 'consumed'
  AND comparison_execution_status IS NULL
  AND consumed_at > now() - sqlc.arg(window_seconds)::int * interval '1 second'
ORDER BY consumed_at DESC
LIMIT 1;

-- name: RecentAgentApprovalOutcome :one
-- ADR-20261107140000 §6: the key's most recent request with the same binding,
-- when it was denied, or expired undecided or unused, within the window. A
-- newer request of any other status (pending, approved, consumed) hides it.
SELECT id, key_id, account_id, org_id, category, method, path, body_sha256, status, decided_by,
       created_at, decided_at, consumed_at, expires_at, decision_note, reason, budget_cost_millicents, comparison_advance,
       comparison_execution_status, comparison_execution_lease_until, comparison_execution_audit_id, comparison_execution_code
FROM (
    SELECT * FROM agent_approval_requests
    WHERE key_id = sqlc.arg(key_id)::uuid
      AND method = sqlc.arg(method)
      AND path = sqlc.arg(path)
      AND body_sha256 IS NOT DISTINCT FROM sqlc.narg(body_sha256)::bytea
    ORDER BY created_at DESC
    LIMIT 1
) latest
WHERE (status = 'denied' AND decided_at > now() - sqlc.arg(window_seconds)::int * interval '1 second')
   OR (status IN ('pending', 'approved') AND expires_at <= now()
       AND expires_at > now() - sqlc.arg(window_seconds)::int * interval '1 second')
   OR (comparison_execution_status IS NOT NULL
       AND expires_at > now() - sqlc.arg(window_seconds)::int * interval '1 second');

-- name: InsertAgentApprovalWebhookDeliveries :execrows
-- ADR-20261107140000 §4, ADR-224: one pending delivery per enabled account
-- receiver of the connector's account subscribed to the event. The ADR-076
-- dispatcher signs, sends and retries it. source_event_id is unique per
-- receiver, so each event of a request is enqueued once.
INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
SELECT w.id, NULL, w.account_id, sqlc.arg(event)::text, sqlc.arg(payload)::jsonb, sqlc.arg(source_event_id)::uuid
  FROM app_webhooks w
 WHERE w.account_id = sqlc.arg(account_id)::uuid AND w.scope = 'account' AND w.enabled
   AND sqlc.arg(event)::text = ANY(w.event_filter)
ON CONFLICT DO NOTHING;

-- name: DecideAgentApproval :one
-- A person approves or denies a request that is still pending and unexpired;
-- a denial may carry a note for the agent (ADR-20261107140000 §6). It returns
-- the decided request for its webhook event (§4).
UPDATE agent_approval_requests
SET status = sqlc.arg(status), decided_by = sqlc.arg(decided_by)::uuid, decided_at = now(),
    decision_note = sqlc.narg(decision_note)
WHERE id = sqlc.arg(id)::uuid AND status = 'pending' AND expires_at > now()
RETURNING id, key_id, account_id, org_id, category, method, path, body_sha256, status, decided_by,
          created_at, decided_at, consumed_at, expires_at, decision_note, reason, budget_cost_millicents, comparison_advance,
          comparison_execution_status, comparison_execution_lease_until, comparison_execution_audit_id, comparison_execution_code;

-- name: InsertAgentApprovalNotification :exec
-- ADR-20261107140000 §5: tell people about a new request; apid inserts it in
-- the request's transaction.
INSERT INTO agent_approval_notifications (approval_id, account_id, org_id, key_id, agent_name, review_url)
VALUES (sqlc.arg(approval_id)::uuid, sqlc.arg(account_id)::uuid, sqlc.narg(org_id)::uuid, sqlc.arg(key_id)::uuid,
        sqlc.arg(agent_name), sqlc.arg(review_url))
ON CONFLICT (approval_id) DO NOTHING;

-- name: ClaimAgentApprovalNotifications :many
-- meterd leases due notifications; a lapsed lease makes a row due again.
UPDATE agent_approval_notifications n
SET lease_until = now() + sqlc.arg(lease_seconds)::int * interval '1 second'
WHERE n.approval_id IN (
    SELECT c.approval_id FROM agent_approval_notifications c
    WHERE c.state = 'pending' AND c.available_at <= now()
      AND (c.lease_until IS NULL OR c.lease_until < now())
    ORDER BY c.available_at
    LIMIT sqlc.arg(max_rows)::int
    FOR UPDATE SKIP LOCKED
)
RETURNING n.approval_id, n.account_id, n.org_id, n.key_id, n.agent_name, n.review_url, n.attempts, n.channels_notified_at;

-- name: PendingAgentApprovalNotificationsForKey :many
-- The key's notifications still waiting whose requests are still pending and
-- unexpired: what one email lists.
SELECT n.approval_id, n.review_url, r.category, r.method, r.path, r.expires_at, r.reason, r.budget_cost_millicents
FROM agent_approval_notifications n
JOIN agent_approval_requests r ON r.id = n.approval_id
WHERE n.key_id = sqlc.arg(key_id)::uuid AND n.state = 'pending'
  AND r.status = 'pending' AND r.expires_at > now()
ORDER BY r.created_at;

-- name: GetAgentApprovalRequestState :one
SELECT status, expires_at FROM agent_approval_requests WHERE id = sqlc.arg(id)::uuid;

-- name: FinishAgentApprovalNotifications :exec
UPDATE agent_approval_notifications
SET state = sqlc.arg(state), finished_at = now(), lease_until = NULL, last_error = sqlc.narg(last_error)
WHERE approval_id = ANY(sqlc.arg(approval_ids)::uuid[]) AND state = 'pending';

-- name: RetryAgentApprovalNotification :exec
-- A failed send waits and tries again; after the last attempt it fails.
UPDATE agent_approval_notifications
SET attempts = attempts + 1, lease_until = NULL, last_error = sqlc.narg(last_error),
    available_at = now() + sqlc.arg(delay_seconds)::int * interval '1 second',
    state = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::int THEN 'failed' ELSE 'pending' END,
    finished_at = CASE WHEN attempts + 1 >= sqlc.arg(max_attempts)::int THEN now() ELSE NULL END
WHERE approval_id = sqlc.arg(approval_id)::uuid AND state = 'pending';

-- name: DeferAgentApprovalNotification :exec
-- The recipient was emailed about this key recently: wait for the window.
UPDATE agent_approval_notifications
SET lease_until = NULL, available_at = sqlc.arg(available_at)
WHERE approval_id = sqlc.arg(approval_id)::uuid AND state = 'pending';

-- name: GetAgentApprovalEmailLastSent :one
SELECT last_sent_at FROM agent_approval_email_log
WHERE recipient_account_id = sqlc.arg(recipient_account_id)::uuid AND key_id = sqlc.arg(key_id)::uuid;

-- name: RecordAgentApprovalEmailSent :exec
INSERT INTO agent_approval_email_log (recipient_account_id, key_id, last_sent_at)
VALUES (sqlc.arg(recipient_account_id)::uuid, sqlc.arg(key_id)::uuid, now())
ON CONFLICT (recipient_account_id, key_id) DO UPDATE SET last_sent_at = now();

-- name: DeleteAgentApprovalChannelBindings :exec
-- ADR-20261107140000 §3: clear one scope's bindings before setting them.
DELETE FROM agent_approval_channel_bindings
WHERE account_id = sqlc.arg(account_id)::uuid AND org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid;

-- name: InsertAgentApprovalChannelBinding :exec
-- The channel must be the account's own.
INSERT INTO agent_approval_channel_bindings (account_id, org_id, channel_id)
SELECT sqlc.arg(account_id)::uuid, sqlc.narg(org_id)::uuid, c.id
  FROM notification_channels c
 WHERE c.id = sqlc.arg(channel_id)::uuid AND c.account_id = sqlc.arg(account_id)::uuid
ON CONFLICT DO NOTHING;

-- name: ListAgentApprovalChannelBindings :many
-- One scope's bound channels, by name.
SELECT c.*
FROM agent_approval_channel_bindings b
JOIN notification_channels c ON c.id = b.channel_id
WHERE b.account_id = sqlc.arg(account_id)::uuid AND b.org_id IS NOT DISTINCT FROM sqlc.narg(org_id)::uuid
ORDER BY c.name;

-- name: NotificationChannelsForAgentApproval :many
-- The channels a request reaches: those the connector bound for its own keys
-- and those bound for the organization the key acts in (§3).
SELECT DISTINCT c.*
FROM agent_approval_channel_bindings b
JOIN notification_channels c ON c.id = b.channel_id
WHERE (b.account_id = sqlc.arg(account_id)::uuid AND b.org_id IS NULL)
   OR (sqlc.narg(org_id)::uuid IS NOT NULL AND b.org_id = sqlc.narg(org_id)::uuid);

-- name: MarkAgentApprovalChannelsNotified :exec
UPDATE agent_approval_notifications SET channels_notified_at = now()
WHERE approval_id = sqlc.arg(approval_id)::uuid AND channels_notified_at IS NULL;

-- name: InsertAPIKeyConnectGrant :exec
-- ADR-20261127160000: the Connect consent that approves a hosted MCP key's
-- deploys; written once, when apid mints the key from the approved sign-in.
INSERT INTO api_key_connect_grants (key_id, granted_by)
VALUES (sqlc.arg(key_id)::uuid, sqlc.arg(granted_by)::uuid);

-- name: GetAPIKeyConnectGrant :one
SELECT granted_by, granted_at FROM api_key_connect_grants WHERE key_id = sqlc.arg(key_id)::uuid;

-- name: LockComparisonApprovalDeployment :one
SELECT d.id::text AS deployment_id, d.app_id::text AS app_id, d.scope, d.status, d.rollout_state,
       d.canary_preset, d.canary_step, d.canary_total_steps, d.traffic_percent, d.stage_state,
       a.org_id AS owning_org_id, coalesce(a.preview_of_slug, '') AS preview_of_slug
FROM deployments d
JOIN apps a ON a.id = d.app_id
WHERE d.id = sqlc.arg(deployment_id)::uuid
FOR UPDATE OF d;

-- name: SetPendingAgentApprovalComparisonAdvance :exec
UPDATE agent_approval_requests
SET comparison_advance = sqlc.arg(comparison_advance)::jsonb
WHERE id = sqlc.arg(id)::uuid AND body_sha256 = sqlc.arg(body_sha256)::bytea
  AND status = 'pending' AND expires_at > now() AND comparison_advance IS NULL;

-- name: QueueApprovedComparisonAdvance :one
-- Consume the approval into the operation in the human decision transaction.
-- A direct API retry cannot also claim it.
UPDATE agent_approval_requests
SET status = 'consumed', decided_by = sqlc.arg(decided_by)::uuid, decided_at = now(),
    consumed_at = now(), comparison_execution_status = 'queued'
WHERE id = sqlc.arg(id)::uuid AND status = 'pending' AND expires_at > clock_timestamp()
  AND comparison_advance IS NOT NULL
RETURNING *;

-- name: ClaimApprovedComparisonAdvance :one
UPDATE agent_approval_requests
SET comparison_execution_status = 'applying', comparison_execution_lease_until = clock_timestamp() + interval '45 seconds'
WHERE id = (
    SELECT id FROM agent_approval_requests
    WHERE comparison_execution_status IN ('queued', 'applying') AND expires_at > clock_timestamp()
      AND (comparison_execution_lease_until IS NULL OR comparison_execution_lease_until <= clock_timestamp())
    ORDER BY decided_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: LockApprovedComparisonAdvance :one
-- Serialize the traffic write with lease replacement and revocation of the key.
SELECT a.* FROM agent_approval_requests a
JOIN api_keys k ON k.id = a.key_id AND k.account_id = a.account_id AND k.org_id = a.org_id
WHERE a.id = sqlc.arg(id)::uuid AND comparison_execution_status = 'applying'
  AND comparison_execution_lease_until = sqlc.arg(lease_until)::timestamptz
  AND comparison_execution_lease_until > clock_timestamp() AND a.expires_at > clock_timestamp()
  AND k.status IN ('active', 'grace') AND (k.expires_at IS NULL OR k.expires_at > clock_timestamp())
FOR UPDATE OF a FOR SHARE OF k;

-- name: CommitApprovedComparisonAdvance :execrows
UPDATE agent_approval_requests
SET comparison_execution_status = 'applied', comparison_execution_lease_until = NULL,
    comparison_execution_audit_id = sqlc.arg(audit_id)::bigint
WHERE id = sqlc.arg(id)::uuid AND comparison_execution_status = 'applying'
  AND comparison_execution_lease_until = sqlc.arg(lease_until)::timestamptz
  AND comparison_execution_lease_until > clock_timestamp() AND expires_at > clock_timestamp();

-- name: FinishApprovedComparisonAdvance :execrows
UPDATE agent_approval_requests
SET comparison_execution_status = sqlc.arg(status)::text, comparison_execution_lease_until = NULL,
    comparison_execution_code = sqlc.arg(code)::text
WHERE id = sqlc.arg(id)::uuid AND comparison_execution_status = 'applying'
  AND comparison_execution_lease_until = sqlc.arg(lease_until)::timestamptz;

-- name: UpsertAPIKeyApprovalCategories :exec
-- ADR-20261104140058 amendment 2026-12-06: a person changes a connection's
-- own categories after it was minted.
INSERT INTO api_key_approval_categories (key_id, categories)
VALUES (sqlc.arg(key_id)::uuid, sqlc.arg(categories)::text[])
ON CONFLICT (key_id) DO UPDATE SET categories = EXCLUDED.categories;

-- name: DeleteAPIKeyApprovalCategories :exec
-- The connection falls back to its account's default.
DELETE FROM api_key_approval_categories WHERE key_id = sqlc.arg(key_id)::uuid;

-- name: GetAccountAgentApprovalDefault :one
SELECT categories FROM account_agent_approval_defaults WHERE account_id = sqlc.arg(account_id)::uuid;

-- name: UpsertAccountAgentApprovalDefault :exec
INSERT INTO account_agent_approval_defaults (account_id, categories, updated_at)
VALUES (sqlc.arg(account_id)::uuid, sqlc.arg(categories)::text[], now())
ON CONFLICT (account_id) DO UPDATE SET categories = EXCLUDED.categories, updated_at = now();

-- name: DeleteAccountAgentApprovalDefault :exec
DELETE FROM account_agent_approval_defaults WHERE account_id = sqlc.arg(account_id)::uuid;
