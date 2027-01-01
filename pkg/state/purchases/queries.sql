-- name: InsertConnection :one
INSERT INTO agent_payment_connections (account_id,org_id,platform_tenant_id,provider,wallet_address,network,livemode,created_by)
VALUES (sqlc.arg(account_id),sqlc.arg(org_id),sqlc.arg(platform_tenant_id),sqlc.arg(provider),sqlc.arg(wallet_address),sqlc.arg(network),sqlc.arg(livemode),sqlc.arg(created_by))
RETURNING *;

-- name: SetConnectionState :execrows
-- A removed connection stays removed.
UPDATE agent_payment_connections SET state=sqlc.arg(state), updated_at=now()
 WHERE id=sqlc.arg(id) AND org_id=sqlc.arg(org_id) AND state<>'removed';

-- name: UsableConnection :one
-- A tenant's wallet pays only for that tenant. The lock makes a pause wait
-- for a reservation that already saw the connection active.
SELECT livemode, network FROM agent_payment_connections
 WHERE id=sqlc.arg(id) AND org_id=sqlc.arg(org_id) AND state='active'
   AND (platform_tenant_id IS NULL OR platform_tenant_id=sqlc.narg(platform_tenant_id)::uuid)
 FOR SHARE;

-- name: SetPolicy :one
INSERT INTO agent_purchase_policies (account_id,org_id,agent_id,platform_tenant_id,max_per_purchase_microusd,max_per_day_microusd,max_per_month_microusd,
  ask_above_microusd,sellers,trust_listed_sellers,expires_at,set_by)
VALUES (sqlc.arg(account_id),sqlc.arg(org_id),sqlc.arg(agent_id),sqlc.arg(platform_tenant_id),sqlc.arg(max_per_purchase),sqlc.arg(max_per_day),sqlc.arg(max_per_month),
  sqlc.arg(ask_above),sqlc.arg(sellers),sqlc.arg(trust_listed_sellers),sqlc.arg(expires_at),sqlc.arg(set_by))
ON CONFLICT ON CONSTRAINT agent_purchase_policies_scope_key DO UPDATE SET max_per_purchase_microusd=excluded.max_per_purchase_microusd,
  max_per_day_microusd=excluded.max_per_day_microusd, max_per_month_microusd=excluded.max_per_month_microusd, ask_above_microusd=excluded.ask_above_microusd,
  sellers=excluded.sellers, trust_listed_sellers=excluded.trust_listed_sellers, expires_at=excluded.expires_at, set_by=excluded.set_by, cleared_at=NULL, updated_at=now()
RETURNING id;

-- name: ClearPolicy :execrows
UPDATE agent_purchase_policies SET cleared_at=now(), updated_at=now()
 WHERE org_id=sqlc.arg(org_id) AND agent_id IS NOT DISTINCT FROM sqlc.narg(agent_id)::uuid
   AND platform_tenant_id IS NOT DISTINCT FROM sqlc.narg(platform_tenant_id)::uuid AND cleared_at IS NULL;

-- name: ClearPolicyByID :execrows
UPDATE agent_purchase_policies SET cleared_at=now(), updated_at=now()
 WHERE id=sqlc.arg(id) AND org_id=sqlc.arg(org_id) AND cleared_at IS NULL;

-- name: PoliciesFor :many
-- Every policy that covers a purchase, in one order, so that reservations
-- lock their totals in the same order. The lock makes a policy change wait
-- for a reservation that was decided under the old one.
SELECT * FROM agent_purchase_policies
 WHERE org_id=sqlc.arg(org_id) AND cleared_at IS NULL
   AND (agent_id IS NULL OR agent_id=sqlc.arg(agent_id))
   AND (platform_tenant_id IS NULL OR platform_tenant_id=sqlc.narg(platform_tenant_id)::uuid)
 ORDER BY id FOR SHARE;

-- name: InsertPurchase :one
INSERT INTO agent_purchases (account_id,org_id,agent_id,platform_tenant_id,connection_id,livemode,run_id,lineage_id,fingerprint,again,outside_content,
  seller,method,url,body_sha256,recipient,network,asset,price_microusd,purpose,state,reason,expires_at,created_at,updated_at)
VALUES (sqlc.arg(account_id),sqlc.arg(org_id),sqlc.arg(agent_id),sqlc.arg(platform_tenant_id),sqlc.arg(connection_id),sqlc.arg(livemode),sqlc.arg(run_id),sqlc.arg(lineage_id),
  sqlc.arg(fingerprint),sqlc.arg(again),sqlc.arg(outside_content),sqlc.arg(seller),sqlc.arg(method),sqlc.arg(url),sqlc.arg(body_sha256),sqlc.arg(recipient),sqlc.arg(network),
  sqlc.arg(asset),sqlc.arg(price),sqlc.arg(purpose),sqlc.arg(state),sqlc.arg(reason),sqlc.arg(expires_at),sqlc.arg(as_of),sqlc.arg(as_of))
ON CONFLICT DO NOTHING RETURNING *;

-- name: LockLivePurchase :one
SELECT * FROM agent_purchases WHERE lineage_id=sqlc.arg(lineage_id) AND fingerprint=sqlc.arg(fingerprint) AND NOT again
   AND state IN ('awaiting_approval','approved','reserved','signed','unknown','paid') FOR UPDATE;

-- name: LockOpenAgain :one
-- A second purchase of the same thing that nobody has paid for yet. A retry
-- goes on with it instead of asking a person once more.
SELECT * FROM agent_purchases WHERE lineage_id=sqlc.arg(lineage_id) AND fingerprint=sqlc.arg(fingerprint) AND again
   AND state IN ('awaiting_approval','approved') ORDER BY created_at DESC, id LIMIT 1 FOR UPDATE;

-- name: DeniedPurchase :one
-- The last answer of a person to this line of runs, if it was no.
SELECT * FROM agent_purchases WHERE lineage_id=sqlc.arg(lineage_id) AND fingerprint=sqlc.arg(fingerprint) AND state='denied'
 ORDER BY created_at DESC, id LIMIT 1;

-- name: LockPurchase :one
SELECT * FROM agent_purchases WHERE id=sqlc.arg(id) FOR UPDATE;

-- name: Purchase :one
SELECT * FROM agent_purchases WHERE id=sqlc.arg(id) AND org_id=sqlc.arg(org_id);

-- name: ChangeOffer :one
-- A new price or recipient is a new question; an earlier answer is dropped.
UPDATE agent_purchases SET connection_id=sqlc.arg(connection_id), livemode=sqlc.arg(livemode), recipient=sqlc.arg(recipient), network=sqlc.arg(network), asset=sqlc.arg(asset),
  price_microusd=sqlc.arg(price), outside_content=sqlc.arg(outside_content), run_id=sqlc.arg(run_id), state=sqlc.arg(state), reason=sqlc.arg(reason),
  expires_at=sqlc.arg(expires_at), approval_id=NULL, decided_by=NULL, decided_at=NULL, updated_at=sqlc.arg(as_of)
 WHERE id=sqlc.arg(id) RETURNING *;

-- name: SetState :one
UPDATE agent_purchases SET state=sqlc.arg(state), reason=sqlc.arg(reason), expires_at=sqlc.arg(expires_at), updated_at=sqlc.arg(as_of)
 WHERE id=sqlc.arg(id) RETURNING *;

-- name: LinkApproval :one
-- Only while the purchase is still what the approval describes.
UPDATE agent_purchases SET approval_id=sqlc.arg(approval_id)::uuid, expires_at=sqlc.arg(expires_at), updated_at=sqlc.arg(as_of)
 WHERE id=sqlc.arg(id) AND state='awaiting_approval' AND updated_at=sqlc.arg(seen) RETURNING *;

-- name: ApprovalAnswer :one
-- What became of a purchase's approval. It is open while the call that asked
-- still waits, because only then a decision is accepted.
SELECT COALESCE(d.decision,'')::text AS decision, d.account_id AS decided_by,
       (a.released_at IS NULL AND a.expires_at>clock_timestamp() AND run.state='running' AND run.cancel_requested_at IS NULL)::boolean AS open
  FROM agent_run_approvals a JOIN agent_runs run ON run.id=a.run_id
  LEFT JOIN agent_run_approval_decisions d ON d.approval_id=a.id
 WHERE a.id=sqlc.arg(id);

-- name: DecidePurchase :one
UPDATE agent_purchases SET state=sqlc.arg(state), decided_by=sqlc.arg(decided_by), decided_at=sqlc.arg(as_of)::timestamptz, expires_at=sqlc.arg(expires_at), updated_at=sqlc.arg(as_of)::timestamptz
 WHERE id=sqlc.arg(id) RETURNING *;

-- name: ReserveTotal :execrows
-- Adds to a total only while it stays within the limit; a limit of zero
-- counts without bounding.
INSERT INTO agent_purchase_totals AS t (policy_id,period,starts_on,livemode,reserved_microusd)
SELECT sqlc.arg(policy_id)::uuid, sqlc.arg(period)::text, sqlc.arg(starts_on)::date, sqlc.arg(livemode)::boolean, sqlc.arg(amount)::bigint
 WHERE sqlc.arg(max_total)::bigint=0 OR sqlc.arg(amount)::bigint<=sqlc.arg(max_total)::bigint
ON CONFLICT (policy_id,period,starts_on,livemode) DO UPDATE SET reserved_microusd=t.reserved_microusd+excluded.reserved_microusd
 WHERE sqlc.arg(max_total)::bigint=0 OR t.reserved_microusd+t.spent_microusd+excluded.reserved_microusd<=sqlc.arg(max_total)::bigint;

-- name: Total :one
SELECT reserved_microusd, spent_microusd FROM agent_purchase_totals
 WHERE policy_id=sqlc.arg(policy_id) AND period=sqlc.arg(period) AND starts_on=sqlc.arg(starts_on) AND livemode=sqlc.arg(livemode);

-- name: ReservePurchase :one
UPDATE agent_purchases SET state='reserved', policy_ids=sqlc.arg(policy_ids)::uuid[], reserved_on=sqlc.arg(reserved_on), expires_at=sqlc.arg(expires_at), updated_at=sqlc.arg(as_of)
 WHERE id=sqlc.arg(id) RETURNING *;

-- name: LockTotals :many
-- The order in which reservations take them.
SELECT policy_id, period, starts_on FROM agent_purchase_totals
 WHERE policy_id=ANY(sqlc.arg(policy_ids)::uuid[]) AND livemode=sqlc.arg(livemode)
   AND ((period='day' AND starts_on=sqlc.arg(reserved_on)::date) OR (period='month' AND starts_on=date_trunc('month',sqlc.arg(reserved_on)::date)::date))
 ORDER BY policy_id, period FOR UPDATE;

-- name: SettleTotal :exec
UPDATE agent_purchase_totals SET reserved_microusd=reserved_microusd-sqlc.arg(held)::bigint, spent_microusd=spent_microusd+sqlc.arg(spent)::bigint
 WHERE policy_id=sqlc.arg(policy_id) AND period=sqlc.arg(period) AND starts_on=sqlc.arg(starts_on) AND livemode=sqlc.arg(livemode);

-- name: SignPurchase :one
UPDATE agent_purchases SET state='signed', signed_payment=sqlc.arg(signed_payment), nonce=sqlc.arg(nonce)::text, expires_at=sqlc.arg(expires_at), updated_at=sqlc.arg(as_of)
 WHERE id=sqlc.arg(id) RETURNING *;

-- name: SettlePurchase :one
UPDATE agent_purchases SET state=sqlc.arg(state), delivered=sqlc.narg(delivered)::boolean, transaction=sqlc.narg(transaction)::text, signed_payment=NULL,
  settled_at=sqlc.arg(as_of)::timestamptz, updated_at=sqlc.arg(as_of)::timestamptz
 WHERE id=sqlc.arg(id) RETURNING *;

-- name: DuePurchases :many
SELECT id FROM agent_purchases WHERE state IN ('awaiting_approval','approved','reserved','signed') AND expires_at<=sqlc.arg(as_of)
 ORDER BY expires_at LIMIT sqlc.arg(max_rows);

-- name: ClaimUnknown :many
-- Payments that may have been settled, the longest unchecked first. Claiming
-- one keeps another worker and the next rounds off it for a while.
UPDATE agent_purchases p SET checked_at=sqlc.arg(as_of)::timestamptz FROM agent_payment_connections c
 WHERE c.id=p.connection_id AND p.id IN (SELECT u.id FROM agent_purchases u WHERE u.state='unknown' AND u.network=ANY(sqlc.arg(networks)::text[])
     AND u.expires_at<sqlc.arg(as_of)::timestamptz AND (u.checked_at IS NULL OR u.checked_at<sqlc.arg(checked_before)::timestamptz)
   ORDER BY u.checked_at NULLS FIRST LIMIT sqlc.arg(max_rows) FOR UPDATE SKIP LOCKED)
RETURNING p.id, p.network, p.asset, p.nonce, p.expires_at, c.wallet_address;

-- name: QueueWebhook :exec
-- One pending delivery per account receiver that named the event (ADR-224).
INSERT INTO app_webhook_deliveries (webhook_id,app_id,account_id,event,payload,source_event_id)
SELECT w.id, NULL, w.account_id, sqlc.arg(event)::text, sqlc.arg(payload)::jsonb, sqlc.arg(purchase_id)::uuid
  FROM app_webhooks w WHERE w.account_id=sqlc.arg(account_id) AND w.scope='account' AND w.enabled AND sqlc.arg(event)::text=ANY(w.event_filter);

-- name: Connections :many
SELECT * FROM agent_payment_connections WHERE org_id=sqlc.arg(org_id) AND state<>'removed' ORDER BY created_at, id LIMIT sqlc.arg(max_rows);

-- name: Connection :one
SELECT * FROM agent_payment_connections WHERE id=sqlc.arg(id) AND org_id=sqlc.arg(org_id);

-- name: ResumeConnection :execrows
-- A wallet whose check has not finished is not resumed.
UPDATE agent_payment_connections SET state='active', updated_at=now()
 WHERE id=sqlc.arg(id) AND org_id=sqlc.arg(org_id) AND state IN ('paused','active');

-- name: CountConnections :one
SELECT count(*) FROM agent_payment_connections WHERE org_id=sqlc.arg(org_id) AND state<>'removed';

-- name: Policies :many
SELECT * FROM agent_purchase_policies WHERE org_id=sqlc.arg(org_id) AND cleared_at IS NULL
 ORDER BY agent_id NULLS FIRST, platform_tenant_id NULLS FIRST LIMIT sqlc.arg(max_rows);

-- name: CountPolicies :one
SELECT count(*) FROM agent_purchase_policies WHERE org_id=sqlc.arg(org_id) AND cleared_at IS NULL;

-- name: TotalsNow :many
-- What the policies' purchases hold and spent in the current day and month.
SELECT policy_id, period, (reserved_microusd+spent_microusd)::bigint AS used FROM agent_purchase_totals
 WHERE policy_id=ANY(sqlc.arg(policy_ids)::uuid[]) AND livemode=sqlc.arg(livemode)
   AND ((period='day' AND starts_on=sqlc.arg(today)::date) OR (period='month' AND starts_on=date_trunc('month',sqlc.arg(today)::date)::date));

-- name: AgentInOrg :one
-- An agent of the organization, by name or ID: its app's organization, or
-- else its account's own.
SELECT a.id FROM agents a LEFT JOIN apps app ON app.id=a.app_id
 WHERE (a.id::text=sqlc.arg(agent)::text OR a.name=sqlc.arg(agent)::text) AND a.state='active' AND a.account_id=sqlc.arg(account_id)
   AND EXISTS (SELECT 1 FROM orgs o WHERE o.id=sqlc.arg(org_id) AND (o.id=app.org_id OR (app.org_id IS NULL AND o.personal_org AND o.personal_owner_account_id=a.account_id)));

-- name: TenantExists :one
SELECT EXISTS (SELECT 1 FROM platform_tenants WHERE id=sqlc.arg(id) AND account_id=sqlc.arg(account_id));

-- name: Purchases :many
-- Newest first. The cursor is the last purchase of the page before.
SELECT p.* FROM agent_purchases p
 WHERE p.org_id=sqlc.arg(org_id)
   AND (sqlc.narg(run_id)::uuid IS NULL OR p.run_id=sqlc.narg(run_id)::uuid)
   AND (sqlc.narg(agent_id)::uuid IS NULL OR p.agent_id=sqlc.narg(agent_id)::uuid)
   AND (sqlc.narg(platform_tenant_id)::uuid IS NULL OR p.platform_tenant_id=sqlc.narg(platform_tenant_id)::uuid)
   AND (sqlc.arg(state)::text='' OR p.state=sqlc.arg(state)::text)
   AND (sqlc.narg(before)::uuid IS NULL OR (p.created_at,p.id)<(SELECT b.created_at,b.id FROM agent_purchases b WHERE b.id=sqlc.narg(before)::uuid AND b.org_id=sqlc.arg(org_id)))
 ORDER BY p.created_at DESC, p.id DESC LIMIT sqlc.arg(max_rows);

-- name: TotalDrift :many
-- Totals that differ from the purchases they count. It should be empty.
SELECT t.policy_id, t.period, t.starts_on, t.reserved_microusd, t.spent_microusd, p.held::bigint AS held, p.paid::bigint AS paid
 FROM agent_purchase_totals t CROSS JOIN LATERAL (
   SELECT COALESCE(sum(a.price_microusd) FILTER (WHERE a.state IN ('reserved','signed','unknown')),0) AS held,
          COALESCE(sum(a.price_microusd) FILTER (WHERE a.state='paid'),0) AS paid
     FROM agent_purchases a WHERE t.policy_id=ANY(a.policy_ids) AND a.livemode=t.livemode
      AND ((t.period='day' AND a.reserved_on=t.starts_on) OR (t.period='month' AND date_trunc('month',a.reserved_on)::date=t.starts_on))) p
 WHERE t.reserved_microusd<>p.held OR t.spent_microusd<>p.paid
 ORDER BY t.policy_id LIMIT sqlc.arg(max_rows);

-- name: Buyer :one
-- What the purchase of a live run depends on. The lineage walks a run's
-- fan-out and the runs it continues back to the first one. A version's owner
-- is its app's organization, or else the account's own.
WITH RECURSIVE line AS (
  SELECT sqlc.arg(run_id)::uuid AS run_id, 0 AS depth
  UNION ALL
  SELECT COALESCE((SELECT m.fanout_run_id FROM agent_run_fanout_members m WHERE m.run_id=line.run_id),
                  (SELECT c.from_run_id FROM agent_run_continuations c WHERE c.run_id=line.run_id)), line.depth+1
    FROM line WHERE line.run_id IS NOT NULL AND line.depth<10000)
SELECT o.id AS org_id, run.agent_id, run.tenant_id,
       (SELECT l.run_id FROM line l WHERE l.run_id IS NOT NULL ORDER BY l.depth DESC LIMIT 1)::uuid AS lineage_id,
       (run.input_untrusted OR run.github_repository IS NOT NULL OR s.taint_source IS NOT NULL)::boolean AS outside_content,
       (run.trigger IN ('test','dev') OR COALESCE(run.outcome_checks_skip='release_test',false))::boolean AS test_only
  FROM agent_runs run
  JOIN agents a ON a.id=run.agent_id
  LEFT JOIN apps app ON app.id=a.app_id
  JOIN orgs o ON NOT o.deleted_pending AND (o.id=app.org_id OR (app.org_id IS NULL AND o.personal_org AND o.personal_owner_account_id=run.account_id))
  LEFT JOIN agent_run_capability_summaries s ON s.run_id=run.id
 WHERE run.id=sqlc.arg(run_id)::uuid AND run.account_id=sqlc.arg(account_id) AND run.lease_token=sqlc.arg(lease_token)::text
   AND run.state='running' AND run.lease_expires_at>clock_timestamp() AND run.cancel_requested_at IS NULL;

-- name: Wallets :many
-- The wallets a run can pay with, the tenant's own first. A run that must not
-- spend real money sees only test networks.
SELECT * FROM agent_payment_connections
 WHERE org_id=sqlc.arg(org_id) AND state='active' AND NOT (livemode AND sqlc.arg(test_only)::boolean)
   AND (platform_tenant_id IS NULL OR platform_tenant_id=sqlc.narg(platform_tenant_id)::uuid)
 ORDER BY platform_tenant_id NULLS LAST, created_at, id;
