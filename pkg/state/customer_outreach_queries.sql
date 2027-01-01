-- Customer outreach emails (ADR-20261224150000). Locks are always taken in
-- the order tenant, trigger setting, messages by ID, so the hourly pass, the
-- sender, the owner and the customer's stop link cannot deadlock.

-- name: ListCustomerOutreachSettings :many
SELECT * FROM customer_outreach_settings WHERE account_id = sqlc.arg(account_id) ORDER BY trigger;

-- name: UpsertCustomerOutreachSetting :exec
INSERT INTO customer_outreach_settings (account_id, trigger, mode, title, body, updated_at)
VALUES (sqlc.arg(account_id), sqlc.arg(trigger), sqlc.arg(mode), sqlc.arg(title), sqlc.arg(body), sqlc.arg(now))
ON CONFLICT (account_id, trigger) DO UPDATE SET
    mode = EXCLUDED.mode, title = EXCLUDED.title, body = EXCLUDED.body, updated_at = EXCLUDED.updated_at;

-- name: GetCustomerOutreachModeForShare :one
-- Holds the trigger's mode until commit, so turning it off waits for the
-- message being created or claimed and then sees it.
SELECT mode FROM customer_outreach_settings
WHERE account_id = sqlc.arg(account_id) AND trigger = sqlc.arg(trigger)
FOR SHARE;

-- name: UpsertCustomerOutreachKey :execrows
-- No row when the account does not own the app.
INSERT INTO customer_outreach_keys (app_id, account_id, key_sealed, updated_at)
SELECT a.id, a.account_id, sqlc.arg(key_sealed)::bytea, sqlc.arg(now)::timestamptz FROM apps a
WHERE a.id = sqlc.arg(app_id) AND a.account_id = sqlc.arg(account_id) AND a.status <> 'deleted'
ON CONFLICT (app_id) DO UPDATE SET
    account_id = EXCLUDED.account_id, key_sealed = EXCLUDED.key_sealed, updated_at = EXCLUDED.updated_at;

-- name: DeleteCustomerOutreachKey :execrows
DELETE FROM customer_outreach_keys WHERE app_id = sqlc.arg(app_id) AND account_id = sqlc.arg(account_id);

-- name: ListCustomerOutreachKeys :many
-- Never the key itself.
SELECT k.app_id, a.slug, k.updated_at FROM customer_outreach_keys k
JOIN apps a ON a.id = k.app_id AND a.account_id = k.account_id
WHERE k.account_id = sqlc.arg(account_id)
ORDER BY a.slug;

-- name: ListCustomerOutreachTargets :many
-- The Auth organization each tenant is, of an app still linked. One with a
-- key comes first. A tenant with none cannot be mailed. tenant_id limits the
-- read to one tenant and app_id to one app.
SELECT DISTINCT ON (o.platform_tenant_id) o.platform_tenant_id AS tenant_id, t.name AS tenant_name,
       (t.status = 'suspended')::boolean AS suspended, o.app_id, o.org_id, k.key_sealed
FROM auth_customer_orgs o
JOIN platform_tenants t ON t.id = o.platform_tenant_id AND t.account_id = o.account_id
JOIN auth_customer_links l ON l.app_id = o.app_id AND l.account_id = o.account_id
JOIN apps a ON a.id = o.app_id AND a.account_id = o.account_id AND a.status <> 'deleted'
LEFT JOIN customer_outreach_keys k ON k.app_id = o.app_id AND k.account_id = o.account_id
WHERE o.account_id = sqlc.arg(account_id) AND o.status = 'linked'
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR o.platform_tenant_id = sqlc.narg(tenant_id)::uuid)
  AND (sqlc.narg(app_id)::uuid IS NULL OR o.app_id = sqlc.narg(app_id)::uuid)
ORDER BY o.platform_tenant_id, (k.app_id IS NULL), o.app_id, o.org_id;

-- name: LockCustomerOutreachTenant :one
SELECT id FROM platform_tenants
WHERE id = sqlc.arg(tenant_id) AND account_id = sqlc.arg(account_id)
FOR NO KEY UPDATE;

-- name: GetCustomerOutreachBlocks :one
-- What stops a message with this trigger: the customer's stop, an open
-- message, an email since recent_since (which an ending trial ignores), or
-- one of the same trigger since trigger_since. Of a message being sent it is
-- not yet known whether it arrives, so it counts. message_id is left out.
-- failed_recent is one of the same trigger that failed since failed_since,
-- unless its app has a newer key. One that failed before its app was known
-- (no_key) waits for a newer key of any of the account's apps.
SELECT EXISTS (SELECT 1 FROM customer_outreach_opt_outs o WHERE o.tenant_id = sqlc.arg(tenant_id)::uuid)::boolean AS opted_out,
       EXISTS (SELECT 1 FROM customer_outreach_messages m
               WHERE m.tenant_id = sqlc.arg(tenant_id)::uuid AND m.finished_at IS NULL
                 AND m.id IS DISTINCT FROM sqlc.narg(message_id)::uuid
                 AND (m.trigger = sqlc.arg(trigger)::text OR sqlc.arg(trigger)::text <> 'trial_ending'))::boolean AS open,
       EXISTS (SELECT 1 FROM customer_outreach_messages m
               WHERE m.tenant_id = sqlc.arg(tenant_id)::uuid AND m.id IS DISTINCT FROM sqlc.narg(message_id)::uuid
                 AND sqlc.arg(trigger)::text <> 'trial_ending'
                 AND (m.status = 'sending' OR m.contacted_at > sqlc.arg(recent_since)::timestamptz))::boolean AS recent,
       EXISTS (SELECT 1 FROM customer_outreach_messages m
               WHERE m.tenant_id = sqlc.arg(tenant_id)::uuid AND m.id IS DISTINCT FROM sqlc.narg(message_id)::uuid
                 AND m.trigger = sqlc.arg(trigger)::text
                 AND (m.contacted_at > sqlc.arg(trigger_since)::timestamptz
                      OR m.status = 'dismissed' AND m.finished_at > sqlc.arg(trigger_since)::timestamptz))::boolean AS trigger_recent,
       EXISTS (SELECT 1 FROM customer_outreach_messages m
               WHERE m.tenant_id = sqlc.arg(tenant_id)::uuid AND m.id IS DISTINCT FROM sqlc.narg(message_id)::uuid
                 AND m.trigger = sqlc.arg(trigger)::text
                 AND m.status = 'failed' AND m.finished_at > sqlc.arg(failed_since)::timestamptz
                 AND NOT EXISTS (SELECT 1 FROM customer_outreach_keys k
                                 WHERE k.account_id = m.account_id AND (m.app_id IS NULL OR k.app_id = m.app_id)
                                   AND k.updated_at > m.finished_at))::boolean AS failed_recent;

-- name: InsertCustomerOutreachMessage :one
INSERT INTO customer_outreach_messages (account_id, tenant_id, trigger, status, plan_id, cause_at, created_at, expires_at, next_attempt_at)
VALUES (sqlc.arg(account_id), sqlc.arg(tenant_id), sqlc.arg(trigger), sqlc.arg(status), sqlc.narg(plan_id), sqlc.narg(cause_at),
        sqlc.arg(now), sqlc.arg(expires_at), sqlc.arg(now))
RETURNING *;

-- name: ExpireCustomerOutreachMessages :execrows
-- Ends drafts and queued messages past their time, of one tenant or of all.
-- Locked rows are left to whoever holds them.
WITH past AS (
    SELECT o.id FROM customer_outreach_messages o
    WHERE o.status IN ('draft', 'queued') AND o.expires_at <= sqlc.arg(now)::timestamptz
      AND (sqlc.narg(tenant_id)::uuid IS NULL OR o.tenant_id = sqlc.narg(tenant_id)::uuid)
    ORDER BY o.id FOR UPDATE SKIP LOCKED
)
UPDATE customer_outreach_messages m
SET status = 'expired', finished_at = sqlc.arg(now)::timestamptz, payload_sealed = NULL
FROM past WHERE m.id = past.id;

-- name: CancelCustomerOutreachMessages :execrows
-- Cancels what has not been sent, for one tenant or one trigger. A message
-- being sent is left: the next claim checks again.
WITH unsent AS (
    SELECT o.id FROM customer_outreach_messages o
    WHERE o.account_id = sqlc.arg(account_id) AND o.status IN ('draft', 'queued')
      AND (sqlc.narg(tenant_id)::uuid IS NULL OR o.tenant_id = sqlc.narg(tenant_id)::uuid)
      AND (sqlc.narg(trigger)::text IS NULL OR o.trigger = sqlc.narg(trigger)::text)
    ORDER BY o.id FOR UPDATE
)
UPDATE customer_outreach_messages m
SET status = 'canceled', reason = sqlc.arg(reason), finished_at = sqlc.arg(now)::timestamptz, payload_sealed = NULL
FROM unsent WHERE m.id = unsent.id;

-- name: ApproveCustomerOutreachMessage :one
UPDATE customer_outreach_messages SET status = 'queued', next_attempt_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND account_id = sqlc.arg(account_id) AND status = 'draft' AND expires_at > sqlc.arg(now)::timestamptz
RETURNING *;

-- name: DismissCustomerOutreachMessage :one
UPDATE customer_outreach_messages SET status = 'dismissed', finished_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND account_id = sqlc.arg(account_id) AND status = 'draft'
RETURNING *;

-- name: GetCustomerOutreachMessage :one
SELECT sqlc.embed(m), t.name AS tenant_name FROM customer_outreach_messages m
JOIN platform_tenants t ON t.id = m.tenant_id
WHERE m.id = sqlc.arg(id) AND m.account_id = sqlc.arg(account_id);

-- name: ListCustomerOutreachMessages :many
-- Newest first, of one tenant or status when given, after the cursor.
SELECT sqlc.embed(m), t.name AS tenant_name FROM customer_outreach_messages m
JOIN platform_tenants t ON t.id = m.tenant_id
WHERE m.account_id = sqlc.arg(account_id)
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR m.tenant_id = sqlc.narg(tenant_id)::uuid)
  AND (sqlc.narg(status)::text IS NULL OR m.status = sqlc.narg(status)::text)
  AND (sqlc.narg(before_at)::timestamptz IS NULL
       OR (m.created_at, m.id) < (sqlc.narg(before_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY m.created_at DESC, m.id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListCustomerOutreachDueAccounts :many
-- Accounts after after with a message to send, in ID order. The sender walks
-- them, so an account whose capability is off cannot hold up the others.
SELECT DISTINCT account_id FROM customer_outreach_messages
WHERE account_id > sqlc.arg(after)::uuid AND status IN ('queued', 'sending')
  AND next_attempt_at <= sqlc.arg(now)::timestamptz AND (lease_until IS NULL OR lease_until <= sqlc.arg(now)::timestamptz)
ORDER BY account_id
LIMIT sqlc.arg(row_limit);

-- name: NextCustomerOutreachMessage :one
-- The account's next message to send, holding its tenant. An ending trial
-- goes first: its date cannot wait. The message is read again under its own
-- lock.
SELECT m.id, m.tenant_id, m.trigger FROM customer_outreach_messages m
JOIN platform_tenants t ON t.id = m.tenant_id
WHERE m.account_id = sqlc.arg(account_id) AND m.status IN ('queued', 'sending')
  AND m.next_attempt_at <= sqlc.arg(now)::timestamptz AND (m.lease_until IS NULL OR m.lease_until <= sqlc.arg(now)::timestamptz)
ORDER BY (m.trigger = 'trial_ending') DESC, m.next_attempt_at, m.id
LIMIT 1
FOR NO KEY UPDATE OF t SKIP LOCKED;

-- name: LockDueCustomerOutreachMessage :one
SELECT * FROM customer_outreach_messages
WHERE id = sqlc.arg(id) AND status IN ('queued', 'sending')
  AND next_attempt_at <= sqlc.arg(now)::timestamptz AND (lease_until IS NULL OR lease_until <= sqlc.arg(now)::timestamptz)
FOR UPDATE;

-- name: ClaimCustomerOutreachMessage :one
-- A lease that ran out leaves a send whose answer is unknown: it counts from
-- when it was claimed.
UPDATE customer_outreach_messages
SET contacted_at = CASE WHEN status = 'sending' THEN claimed_at ELSE contacted_at END,
    status = 'sending', attempts = attempts + 1, lease_id = sqlc.arg(lease_id)::uuid,
    lease_until = sqlc.arg(lease_until)::timestamptz, claimed_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: EndDueCustomerOutreachMessage :exec
-- Ends a message the claim refused to send.
UPDATE customer_outreach_messages
SET contacted_at = CASE WHEN status = 'sending' THEN claimed_at ELSE contacted_at END,
    status = sqlc.arg(status), reason = sqlc.arg(reason), finished_at = sqlc.arg(now)::timestamptz,
    lease_id = NULL, lease_until = NULL, payload_sealed = NULL
WHERE id = sqlc.arg(id);

-- name: SetCustomerOutreachPayload :execrows
-- Fixes the bytes and where they go, once, before the first attempt.
UPDATE customer_outreach_messages
SET payload_sealed = sqlc.arg(payload_sealed)::bytea, stop_token_hash = sqlc.arg(stop_token_hash)::bytea,
    app_id = sqlc.arg(app_id)::uuid, org_id = sqlc.arg(org_id)::uuid
WHERE id = sqlc.arg(id) AND status = 'sending' AND lease_id = sqlc.arg(lease_id)::uuid AND payload_sealed IS NULL;

-- name: RetryCustomerOutreachMessage :execrows
-- unknown is a send whose answer was lost: it counts as an email.
UPDATE customer_outreach_messages
SET status = 'queued', next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz, lease_id = NULL, lease_until = NULL,
    contacted_at = CASE WHEN sqlc.arg(unknown)::boolean THEN claimed_at ELSE contacted_at END
WHERE id = sqlc.arg(id) AND status = 'sending' AND lease_id = sqlc.arg(lease_id)::uuid;

-- name: FinishCustomerOutreachMessage :execrows
UPDATE customer_outreach_messages
SET status = sqlc.arg(status)::text, reason = sqlc.arg(reason), finished_at = sqlc.arg(now)::timestamptz,
    lease_id = NULL, lease_until = NULL, payload_sealed = NULL,
    contacted_at = CASE WHEN sqlc.arg(status)::text = 'sent' THEN sqlc.arg(now)::timestamptz
                        WHEN sqlc.arg(unknown)::boolean THEN claimed_at ELSE contacted_at END
WHERE id = sqlc.arg(id) AND status = 'sending' AND lease_id = sqlc.arg(lease_id)::uuid;

-- name: GetCustomerOutreachStop :one
-- The customer a stop link is for.
SELECT m.account_id, m.tenant_id, t.name,
       EXISTS (SELECT 1 FROM customer_outreach_opt_outs o WHERE o.tenant_id = m.tenant_id)::boolean AS opted_out
FROM customer_outreach_messages m
JOIN platform_tenants t ON t.id = m.tenant_id
WHERE m.stop_token_hash = ANY (sqlc.arg(token_hashes)::bytea[]);

-- name: InsertCustomerOutreachOptOut :exec
-- The first stop is kept, except that the customer's own replaces the
-- owner's.
INSERT INTO customer_outreach_opt_outs (tenant_id, account_id, source, opted_out_at)
VALUES (sqlc.arg(tenant_id), sqlc.arg(account_id), sqlc.arg(source), sqlc.arg(now))
ON CONFLICT (tenant_id) DO UPDATE SET source = EXCLUDED.source, opted_out_at = EXCLUDED.opted_out_at
WHERE customer_outreach_opt_outs.source = 'owner' AND EXCLUDED.source = 'customer';

-- name: DeleteCustomerOutreachOptOut :execrows
DELETE FROM customer_outreach_opt_outs WHERE tenant_id = sqlc.arg(tenant_id) AND account_id = sqlc.arg(account_id);

-- name: ListCustomerOutreachOptOuts :many
SELECT tenant_id, source, opted_out_at FROM customer_outreach_opt_outs
WHERE account_id = sqlc.arg(account_id)
  AND (sqlc.narg(tenant_id)::uuid IS NULL OR tenant_id = sqlc.narg(tenant_id)::uuid);

-- name: DeleteCustomerOutreachMessagesBefore :execrows
DELETE FROM customer_outreach_messages WHERE finished_at < sqlc.arg(before)::timestamptz;
