-- name: InsertPublisher :execrows
INSERT INTO market_publishers (account_id,handle,display_name)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(handle),sqlc.arg(display_name)) ON CONFLICT DO NOTHING;

-- name: Publisher :one
SELECT account_id::text AS account_id, handle, display_name, created_at FROM market_publishers
 WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: LockPublisher :one
SELECT handle FROM market_publishers WHERE account_id=sqlc.arg(account_id)::text::uuid FOR UPDATE;

-- name: OwnedApp :one
SELECT id::text AS id, (route_of_app_id IS NOT NULL)::boolean AS route_only FROM apps WHERE slug=sqlc.arg(slug) AND account_id=sqlc.arg(account_id)::text::uuid AND status<>'deleted';

-- name: LockListingByName :one
SELECT l.id::text AS id, l.kind, l.state, l.revision, l.price_revision, COALESCE(l.app_id::text,'')::text AS app_id, COALESCE(r.content->>'skill','')::text AS skill
 FROM market_listings l JOIN market_listing_revisions r ON r.listing_id=l.id AND r.revision=l.revision
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid AND l.name=sqlc.arg(name) FOR UPDATE OF l;

-- name: InsertListing :one
INSERT INTO market_listings (account_id,app_id,name,kind)
VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(app_id)::text::uuid,sqlc.arg(name),sqlc.arg(kind)) RETURNING id::text AS id;

-- name: UpdateListing :exec
UPDATE market_listings SET app_id=sqlc.arg(app_id)::text::uuid, state='published', state_reason='', revision=sqlc.arg(revision),
 price_revision=sqlc.arg(price_revision), updated_at=now() WHERE id=sqlc.arg(id)::text::uuid;

-- name: InsertListingRevision :exec
INSERT INTO market_listing_revisions (listing_id,revision,content,created_by)
VALUES (sqlc.arg(listing_id)::text::uuid,sqlc.arg(revision),sqlc.arg(content),sqlc.narg(created_by)::text::uuid);

-- name: InsertPriceRevision :exec
INSERT INTO market_price_revisions (listing_id,revision,price,fee_basis_points,existing_from,created_by)
VALUES (sqlc.arg(listing_id)::text::uuid,sqlc.arg(revision),sqlc.arg(price),sqlc.arg(fee_basis_points),sqlc.arg(existing_from),sqlc.narg(created_by)::text::uuid);

-- name: PricesPaid :many
-- Every price a buyer who already uses the listing can pay at a time: the one
-- in force, and later ones that buyers joined at before they took effect.
SELECT p.price FROM market_price_revisions p CROSS JOIN LATERAL (SELECT max(f.revision) AS revision FROM market_price_revisions f
  WHERE f.listing_id=p.listing_id AND f.existing_from<=sqlc.arg(as_of)::timestamptz) f
 WHERE p.listing_id=sqlc.arg(listing_id)::text::uuid AND (p.revision=f.revision OR (p.revision>f.revision
  AND EXISTS (SELECT 1 FROM market_subscriptions s WHERE s.listing_id=p.listing_id AND s.joined_price_revision=p.revision AND s.ended_at IS NULL)))
 ORDER BY p.revision;

-- name: DropPendingPrices :exec
-- A newer price replaces rises that have not taken effect.
UPDATE market_price_revisions SET existing_from=NULL
 WHERE listing_id=sqlc.arg(listing_id)::text::uuid AND existing_from>sqlc.arg(as_of)::timestamptz;

-- name: SetListingState :execrows
UPDATE market_listings SET state=sqlc.arg(state), state_reason=sqlc.arg(reason), updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND name=sqlc.arg(name) AND state<>'suspended';

-- name: SuspendListing :execrows
UPDATE market_listings SET state='suspended', state_reason=sqlc.arg(reason), updated_at=now() WHERE id=sqlc.arg(id)::text::uuid;

-- name: LiftSuspension :execrows
-- The publisher decides when to publish it again.
UPDATE market_listings SET state='unpublished', state_reason='', updated_at=now() WHERE id=sqlc.arg(id)::text::uuid AND state='suspended';

-- name: ListingByAddress :one
SELECT l.id::text AS id, l.account_id::text AS account_id, l.app_id::text AS app_id, a.slug AS app, p.handle, p.display_name, l.name, l.kind,
 l.revision, l.price_revision, r.content, pr.price, pr.fee_basis_points
 FROM market_publishers p JOIN market_listings l ON l.account_id=p.account_id JOIN apps a ON a.id=l.app_id
 JOIN market_listing_revisions r ON r.listing_id=l.id AND r.revision=l.revision
 JOIN market_price_revisions pr ON pr.listing_id=l.id AND pr.revision=l.price_revision
 WHERE p.handle=sqlc.arg(handle) AND l.name=sqlc.arg(name) AND l.state='published';

-- name: LockListingForSubscribe :one
SELECT l.account_id::text AS account_id, l.price_revision, l.kind, l.app_id::text AS app_id FROM market_listings l
 WHERE l.id=sqlc.arg(id)::text::uuid AND l.state='published' AND l.app_id IS NOT NULL FOR SHARE;

-- name: InsertSubscription :one
INSERT INTO market_subscriptions (listing_id,buyer_account_id,buyer_org_id,joined_price_revision,monthly_limit_millicents,created_by)
VALUES (sqlc.arg(listing_id)::text::uuid,sqlc.arg(account_id)::text::uuid,sqlc.arg(org_id)::text::uuid,sqlc.arg(price_revision),
 sqlc.arg(monthly_limit),sqlc.narg(created_by)::text::uuid)
ON CONFLICT (buyer_org_id,listing_id) WHERE ended_at IS NULL DO NOTHING RETURNING id::text AS id;

-- name: SetMonthlyLimit :execrows
UPDATE market_subscriptions SET monthly_limit_millicents=sqlc.arg(monthly_limit)
 WHERE id=sqlc.arg(id)::text::uuid AND buyer_org_id=sqlc.arg(org_id)::text::uuid AND ended_at IS NULL;

-- name: EndSubscription :one
UPDATE market_subscriptions SET ended_at=now()
 WHERE id=sqlc.arg(id)::text::uuid AND buyer_org_id=sqlc.arg(org_id)::text::uuid AND ended_at IS NULL
 RETURNING COALESCE(allowance_id::text,'')::text AS allowance_id;

-- name: SubscriptionTerms :one
-- The newest price that applies to the buyer: the one it joined at, or a
-- later one whose notice has passed. The account that enabled the service pays,
-- so the service stops once that account leaves the organization.
SELECT s.id::text AS id, s.listing_id::text AS listing_id, s.buyer_account_id::text AS buyer_account_id, l.account_id::text AS publisher_account_id,
 l.revision AS listing_revision, s.monthly_limit_millicents, pr.revision AS price_revision, pr.price, pr.fee_basis_points
 FROM market_subscriptions s JOIN market_listings l ON l.id=s.listing_id AND l.state='published' AND l.app_id IS NOT NULL
 JOIN LATERAL (SELECT p.revision, p.price, p.fee_basis_points FROM market_price_revisions p WHERE p.listing_id=l.id
  AND (p.revision=s.joined_price_revision OR (p.revision>s.joined_price_revision AND p.existing_from<=sqlc.arg(as_of)::timestamptz))
  ORDER BY p.revision DESC LIMIT 1) pr ON true
 WHERE s.buyer_org_id=sqlc.arg(org_id)::text::uuid AND s.listing_id=sqlc.arg(listing_id)::text::uuid AND s.ended_at IS NULL
 AND (EXISTS (SELECT 1 FROM org_memberships m WHERE m.org_id=s.buyer_org_id AND m.account_id=s.buyer_account_id AND m.removed_at IS NULL)
  OR EXISTS (SELECT 1 FROM orgs o WHERE o.id=s.buyer_org_id AND o.personal_owner_account_id=s.buyer_account_id));

-- name: ReserveMonth :execrows
-- One statement decides, so parallel calls cannot pass the limit together.
INSERT INTO market_subscription_months AS m (subscription_id,month,reserved_millicents)
SELECT s.id, sqlc.arg(month)::date, sqlc.arg(amount)::bigint FROM market_subscriptions s JOIN market_listings l ON l.id=s.listing_id
 WHERE s.id=sqlc.arg(subscription_id)::text::uuid AND s.ended_at IS NULL AND l.state='published' AND l.app_id IS NOT NULL
 AND s.monthly_limit_millicents>=sqlc.arg(amount)::bigint
ON CONFLICT (subscription_id,month) DO UPDATE SET reserved_millicents=m.reserved_millicents+excluded.reserved_millicents
 WHERE m.reserved_millicents+m.charged_millicents+excluded.reserved_millicents
  <=(SELECT s.monthly_limit_millicents FROM market_subscriptions s WHERE s.id=m.subscription_id);

-- name: MonthState :one
SELECT s.monthly_limit_millicents, (s.ended_at IS NULL AND l.state='published' AND l.app_id IS NOT NULL)::boolean AS live,
 COALESCE(m.reserved_millicents+m.charged_millicents,0)::bigint AS used
 FROM market_subscriptions s JOIN market_listings l ON l.id=s.listing_id
 LEFT JOIN market_subscription_months m ON m.subscription_id=s.id AND m.month=sqlc.arg(month)::date
 WHERE s.id=sqlc.arg(subscription_id)::text::uuid;

-- name: ReserveBalance :execrows
UPDATE market_balances SET reserved_millicents=reserved_millicents+sqlc.arg(amount)::bigint, updated_at=now()
 WHERE account_id=sqlc.arg(account_id)::text::uuid AND balance_millicents-reserved_millicents>=sqlc.arg(amount)::bigint;

-- name: InsertCall :execrows
INSERT INTO market_calls (id,subscription_id,listing_id,buyer_account_id,publisher_account_id,listing_revision,price_revision,fee_basis_points,
 tool,month,reserved_millicents,created_at,expires_at)
VALUES (sqlc.arg(id)::text::uuid,sqlc.arg(subscription_id)::text::uuid,sqlc.arg(listing_id)::text::uuid,sqlc.arg(buyer_account_id)::text::uuid,
 sqlc.arg(publisher_account_id)::text::uuid,sqlc.arg(listing_revision),sqlc.arg(price_revision),sqlc.arg(fee_basis_points),sqlc.arg(tool),
 sqlc.arg(month)::date,sqlc.arg(amount)::bigint,sqlc.arg(created_at)::timestamptz,sqlc.arg(expires_at)::timestamptz)
ON CONFLICT (id) DO NOTHING;

-- name: LockOpenCall :one
SELECT c.id::text AS id, c.subscription_id::text AS subscription_id, c.listing_id::text AS listing_id, c.buyer_account_id::text AS buyer_account_id,
 c.publisher_account_id::text AS publisher_account_id, c.fee_basis_points, c.tool, c.month, c.reserved_millicents, p.price
 FROM market_calls c LEFT JOIN market_price_revisions p ON p.listing_id=c.listing_id AND p.revision=c.price_revision
 WHERE c.id=sqlc.arg(id)::text::uuid AND c.state='reserved' FOR UPDATE OF c;

-- name: ExpiredCalls :many
SELECT id::text AS id FROM market_calls WHERE state='reserved' AND expires_at<=sqlc.arg(as_of)::timestamptz
 ORDER BY expires_at LIMIT sqlc.arg(max_calls);

-- name: SettleCall :exec
UPDATE market_calls SET state=sqlc.arg(state), outcome=sqlc.arg(outcome), charged_millicents=sqlc.arg(charged)::bigint, units=sqlc.arg(units)::bigint,
 metered=sqlc.arg(metered), settled_at=sqlc.arg(settled_at)::timestamptz WHERE id=sqlc.arg(id)::text::uuid;

-- name: SettleMonth :exec
UPDATE market_subscription_months SET reserved_millicents=reserved_millicents-sqlc.arg(reserved)::bigint,
 charged_millicents=charged_millicents+sqlc.arg(charged)::bigint
 WHERE subscription_id=sqlc.arg(subscription_id)::text::uuid AND month=sqlc.arg(month)::date;

-- name: SettleBalance :exec
UPDATE market_balances SET reserved_millicents=reserved_millicents-sqlc.arg(reserved)::bigint,
 balance_millicents=balance_millicents-sqlc.arg(charged)::bigint, updated_at=now() WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: InsertCharge :exec
INSERT INTO market_ledger_entries (kind,call_id,listing_id,buyer_account_id,publisher_account_id,buyer_millicents,publisher_millicents,fee_millicents,created_at)
VALUES ('charge',sqlc.arg(call_id)::text::uuid,sqlc.arg(listing_id)::text::uuid,sqlc.arg(buyer_account_id)::text::uuid,
 sqlc.arg(publisher_account_id)::text::uuid,-sqlc.arg(amount)::bigint,sqlc.arg(amount)::bigint-sqlc.arg(fee)::bigint,sqlc.arg(fee)::bigint,sqlc.arg(created_at)::timestamptz);

-- name: LockChargedCall :one
SELECT subscription_id::text AS subscription_id, buyer_account_id::text AS buyer_account_id, month, charged_millicents FROM market_calls
 WHERE id=sqlc.arg(id)::text::uuid AND publisher_account_id=sqlc.arg(publisher_account_id)::text::uuid AND state='charged' FOR UPDATE;

-- name: RefundCall :exec
UPDATE market_calls SET state='refunded' WHERE id=sqlc.arg(id)::text::uuid;

-- name: InsertRefund :execrows
INSERT INTO market_ledger_entries (kind,call_id,listing_id,buyer_account_id,publisher_account_id,buyer_millicents,publisher_millicents,fee_millicents,reason,created_by)
SELECT 'refund',call_id,listing_id,buyer_account_id,publisher_account_id,-buyer_millicents,-publisher_millicents,-fee_millicents,
 sqlc.arg(reason),sqlc.narg(created_by)::text::uuid FROM market_ledger_entries WHERE call_id=sqlc.arg(call_id)::text::uuid AND kind='charge';

-- name: InsertCredit :execrows
INSERT INTO market_ledger_entries (id,kind,buyer_account_id,buyer_millicents,credit_millicents,reason,created_by)
VALUES (sqlc.arg(id)::text::uuid,'credit',sqlc.arg(account_id)::text::uuid,sqlc.arg(amount)::bigint,-sqlc.arg(amount)::bigint,sqlc.arg(reason),
 sqlc.narg(created_by)::text::uuid) ON CONFLICT (id) DO NOTHING;

-- name: CreditMatches :one
SELECT (kind='credit' AND buyer_account_id=sqlc.arg(account_id)::text::uuid AND buyer_millicents=sqlc.arg(amount)::bigint)::boolean
 FROM market_ledger_entries WHERE id=sqlc.arg(id)::text::uuid;

-- name: AddBalance :one
INSERT INTO market_balances AS b (account_id,balance_millicents) VALUES (sqlc.arg(account_id)::text::uuid,sqlc.arg(amount)::bigint)
ON CONFLICT (account_id) DO UPDATE SET balance_millicents=b.balance_millicents+excluded.balance_millicents, updated_at=now()
RETURNING balance_millicents, reserved_millicents;

-- name: Balance :one
SELECT balance_millicents, reserved_millicents FROM market_balances WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: Earnings :one
SELECT COALESCE(sum(publisher_millicents),0)::bigint AS earned, COALESCE(sum(fee_millicents),0)::bigint AS fees,
 count(*) FILTER (WHERE kind='charge')::bigint AS charges, count(*) FILTER (WHERE kind='refund')::bigint AS refunds
 FROM market_ledger_entries WHERE publisher_account_id=sqlc.arg(account_id)::text::uuid
 AND created_at>=sqlc.arg(since)::timestamptz AND created_at<sqlc.arg(until)::timestamptz;

-- name: ServiceSales :many
-- Each of the publisher's services in a month: money from the ledger, so it
-- adds up to Earnings, and calls by when they started. busy_ms is how long the
-- calls ran, by the clock; an expired call has no known end, so it counts none.
SELECT l.id::text AS id, l.name, l.kind, l.state, COALESCE(l.app_id::text,'')::text AS app_id, COALESCE(a.slug,'')::text AS app, pr.price,
 COALESCE(m.sales,0)::bigint AS sales, COALESCE(m.refunded,0)::bigint AS refunded, COALESCE(m.fees,0)::bigint AS fees, COALESCE(m.earned,0)::bigint AS earned,
 COALESCE(c.calls,0)::bigint AS calls, COALESCE(c.succeeded,0)::bigint AS succeeded, COALESCE(c.failed,0)::bigint AS failed, COALESCE(c.unmetered,0)::bigint AS unmetered,
 COALESCE(c.charged,0)::bigint AS charged, COALESCE(c.units,0)::bigint AS units, COALESCE(c.busy_ms,0)::bigint AS busy_ms, COALESCE(c.failed_ms,0)::bigint AS failed_ms
 FROM market_listings l LEFT JOIN apps a ON a.id=l.app_id
 JOIN market_price_revisions pr ON pr.listing_id=l.id AND pr.revision=l.price_revision
 LEFT JOIN (SELECT listing_id, -sum(buyer_millicents) AS sales, COALESCE(sum(buyer_millicents) FILTER (WHERE kind='refund'),0) AS refunded,
   sum(fee_millicents) AS fees, sum(publisher_millicents) AS earned
  FROM market_ledger_entries WHERE publisher_account_id=sqlc.arg(account_id)::text::uuid
  AND created_at>=sqlc.arg(since)::timestamptz AND created_at<sqlc.arg(until)::timestamptz GROUP BY listing_id) m ON m.listing_id=l.id
 LEFT JOIN LATERAL (SELECT count(*) AS calls, count(*) FILTER (WHERE mc.outcome IN ('succeeded','disconnected')) AS succeeded,
   count(*) FILTER (WHERE mc.outcome='failed') AS failed,
   count(*) FILTER (WHERE mc.outcome='succeeded' AND mc.state='free' AND NOT mc.metered AND cp.price->>'model'='unit') AS unmetered,
   count(*) FILTER (WHERE mc.state='charged') AS charged, sum(mc.units) FILTER (WHERE mc.state='charged') AS units,
   sum(ms.v) FILTER (WHERE mc.outcome<>'expired') AS busy_ms, sum(ms.v) FILTER (WHERE mc.outcome='failed') AS failed_ms
  FROM market_calls mc JOIN market_price_revisions cp ON cp.listing_id=mc.listing_id AND cp.revision=mc.price_revision,
   LATERAL (SELECT GREATEST(0,extract(epoch FROM mc.settled_at-mc.created_at)*1000) AS v) ms
  WHERE mc.listing_id=l.id AND mc.state<>'reserved'
  AND mc.created_at>=sqlc.arg(since)::timestamptz AND mc.created_at<sqlc.arg(until)::timestamptz) c ON true
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid ORDER BY l.name;

-- name: AppAISpend :many
-- What each app spent through the AI gateway.
SELECT u.caller::text AS app_id, sum(u.cost_millicents)::bigint AS millicents
 FROM outbound_ai_usage_daily u JOIN outbound_integrations i ON i.id=u.integration_id
 WHERE i.account_id=sqlc.arg(account_id)::text::uuid AND u.caller=ANY(sqlc.arg(app_ids)::text[])
 AND u.usage_date>=sqlc.arg(since)::date AND u.usage_date<sqlc.arg(until)::date GROUP BY u.caller;

-- name: TaggedAISpend :many
-- What the account's AI gateway calls with one of the tags spent.
SELECT u.tag, sum(u.cost_millicents)::bigint AS millicents
 FROM outbound_ai_tag_usage_daily u JOIN outbound_integrations i ON i.id=u.integration_id
 WHERE i.account_id=sqlc.arg(account_id)::text::uuid AND u.tag=ANY(sqlc.arg(tags)::text[])
 AND u.usage_date>=sqlc.arg(since)::date AND u.usage_date<sqlc.arg(until)::date GROUP BY u.tag;

-- name: BalanceDrift :many
-- Balances that differ from the ledger, or whose reservations differ from
-- the open calls. The query sees one snapshot, so running calls do not show.
SELECT b.account_id::text AS account_id, b.balance_millicents, COALESCE(l.total,0)::bigint AS ledger_millicents, b.reserved_millicents,
 COALESCE(c.total,0)::bigint AS open_millicents
 FROM market_balances b
 LEFT JOIN (SELECT buyer_account_id, sum(buyer_millicents) AS total FROM market_ledger_entries GROUP BY 1) l ON l.buyer_account_id=b.account_id
 LEFT JOIN (SELECT buyer_account_id, sum(reserved_millicents) AS total FROM market_calls WHERE state='reserved' GROUP BY 1) c ON c.buyer_account_id=b.account_id
 WHERE b.balance_millicents<>COALESCE(l.total,0) OR b.reserved_millicents<>COALESCE(c.total,0)
 ORDER BY b.account_id LIMIT sqlc.arg(max_rows);

-- name: OwnListings :many
SELECT l.id::text AS id, COALESCE(a.slug,'')::text AS app, l.name, l.kind, l.state, l.state_reason, l.revision, l.price_revision, l.updated_at,
 r.content, pr.price, pr.fee_basis_points,
 (SELECT count(*) FROM market_subscriptions s WHERE s.listing_id=l.id AND s.ended_at IS NULL)::bigint AS buyers
 FROM market_listings l LEFT JOIN apps a ON a.id=l.app_id
 JOIN market_listing_revisions r ON r.listing_id=l.id AND r.revision=l.revision
 JOIN market_price_revisions pr ON pr.listing_id=l.id AND pr.revision=l.price_revision
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid ORDER BY l.name;

-- name: CountListings :one
SELECT count(*)::integer FROM market_listings WHERE account_id=sqlc.arg(account_id)::text::uuid;

-- name: Subscriptions :many
SELECT s.id::text AS id, s.listing_id::text AS listing_id, p.handle, l.name, l.kind, (l.state='published' AND l.app_id IS NOT NULL
  AND (EXISTS (SELECT 1 FROM org_memberships m WHERE m.org_id=s.buyer_org_id AND m.account_id=s.buyer_account_id AND m.removed_at IS NULL)
  OR EXISTS (SELECT 1 FROM orgs o WHERE o.id=s.buyer_org_id AND o.personal_owner_account_id=s.buyer_account_id)))::boolean AS available,
 s.monthly_limit_millicents, s.created_at, COALESCE(m.reserved_millicents,0)::bigint AS reserved_millicents, COALESCE(m.charged_millicents,0)::bigint AS charged_millicents,
 pr.price
 FROM market_subscriptions s JOIN market_listings l ON l.id=s.listing_id JOIN market_publishers p ON p.account_id=l.account_id
 LEFT JOIN market_subscription_months m ON m.subscription_id=s.id AND m.month=sqlc.arg(month)::date
 JOIN LATERAL (SELECT x.price FROM market_price_revisions x WHERE x.listing_id=l.id
  AND (x.revision=s.joined_price_revision OR (x.revision>s.joined_price_revision AND x.existing_from<=sqlc.arg(as_of)::timestamptz))
  ORDER BY x.revision DESC LIMIT 1) pr ON true
 WHERE s.buyer_org_id=sqlc.arg(org_id)::text::uuid AND s.ended_at IS NULL ORDER BY s.created_at, s.id;

-- name: CountSubscriptions :one
SELECT count(*)::integer FROM market_subscriptions WHERE buyer_org_id=sqlc.arg(org_id)::text::uuid AND ended_at IS NULL;

-- name: PersonalOrg :one
SELECT id::text AS id FROM orgs WHERE personal_owner_account_id=sqlc.arg(account_id)::text::uuid AND personal_org;

-- name: PaidRoutes :many
-- Routes that answer only marketplace calls. A suspended listing keeps its
-- route closed: its publisher never offered it for free.
SELECT l.app_id::text AS app_id, (r.content->>'method')::text AS method, (r.content->>'path')::text AS path
 FROM market_listings l JOIN market_listing_revisions r ON r.listing_id=l.id AND r.revision=l.revision
 WHERE l.kind='route' AND l.state IN ('published','suspended') AND l.app_id IS NOT NULL
 AND r.content->>'allow_direct' IS DISTINCT FROM 'true';

-- name: HostInUse :one
-- Listings in any state count: a buyer still reads the calls of a service
-- that is no longer sold. The host does not serve agents.
SELECT EXISTS (SELECT 1 FROM market_listings WHERE kind<>'agent')::boolean AS in_use;

-- name: AnyListed :one
SELECT EXISTS (SELECT 1 FROM market_listings)::boolean AS listed;

-- name: StoredCallJob :one
SELECT i.id::text AS id FROM market_call_jobs j JOIN invocations i ON i.id=j.invocation_id WHERE j.call_id=sqlc.arg(call_id)::text::uuid;

-- name: InsertCallJob :exec
-- The row is written before the job is stored. A call that ended without
-- storing its job, because the queue was full, gives the job to the next one.
INSERT INTO market_call_jobs AS j (call_id,invocation_id) VALUES (sqlc.arg(call_id)::text::uuid,sqlc.arg(invocation_id)::text::uuid)
ON CONFLICT (invocation_id) DO UPDATE SET call_id=excluded.call_id
 WHERE NOT EXISTS (SELECT 1 FROM invocations i WHERE i.id=j.invocation_id)
 AND NOT EXISTS (SELECT 1 FROM market_calls c WHERE c.id=j.call_id AND c.state='reserved');

-- name: CallOfJob :one
SELECT c.id::text AS id, c.tool FROM market_call_jobs j JOIN market_calls c ON c.id=j.call_id WHERE j.invocation_id=sqlc.arg(invocation_id)::text::uuid;

-- name: ExtendCall :execrows
UPDATE market_calls SET expires_at=sqlc.arg(expires_at)::timestamptz WHERE id=sqlc.arg(id)::text::uuid AND state='reserved';

-- name: SetJobMeters :execrows
UPDATE market_call_jobs SET meters=sqlc.arg(meters)::jsonb WHERE invocation_id=sqlc.arg(invocation_id)::text::uuid;

-- name: SetJobRefusal :execrows
-- The job is still being delivered; failing it afterwards keeps its result.
UPDATE invocations i SET result=sqlc.arg(refusal)::jsonb WHERE i.id=sqlc.arg(invocation_id)::text::uuid AND i.state='dispatching'
 AND EXISTS (SELECT 1 FROM market_call_jobs j WHERE j.invocation_id=i.id);

-- name: FinishedJobs :many
SELECT c.id::text AS id, c.tool, i.state, j.meters, COALESCE(p.price->>'unit','')::text AS unit
 FROM market_calls c JOIN market_call_jobs j ON j.call_id=c.id JOIN invocations i ON i.id=j.invocation_id
 LEFT JOIN market_price_revisions p ON p.listing_id=c.listing_id AND p.revision=c.price_revision
 WHERE c.state='reserved' AND i.state NOT IN ('pending','dispatching')
 AND (sqlc.arg(call_id)::text='' OR c.id::text=sqlc.arg(call_id)::text) ORDER BY c.expires_at LIMIT sqlc.arg(max_calls);

-- name: BuyerCall :one
SELECT c.id::text AS id, c.state, c.outcome, c.units, c.charged_millicents, c.created_at, c.settled_at, i.result
 FROM market_calls c JOIN market_subscriptions s ON s.id=c.subscription_id
 LEFT JOIN market_call_jobs j ON j.call_id=c.id LEFT JOIN invocations i ON i.id=j.invocation_id
 WHERE c.id=sqlc.arg(id)::text::uuid AND s.buyer_org_id=sqlc.arg(org_id)::text::uuid;

-- name: AgentOffersSkill :one
-- The agent is listed for other accounts with the skill, and the card of its
-- live release (the one the agent directory serves) has it.
SELECT EXISTS (SELECT 1 FROM agent_listings l WHERE l.app_id=sqlc.arg(app_id)::text::uuid AND l.revoked_at IS NULL
  AND (cardinality(l.skills)=0 OR sqlc.arg(skill)::text=ANY(l.skills)))
 AND EXISTS (SELECT 1 FROM agent_cards c, jsonb_array_elements(c.card->'skills') s
  WHERE s->>'id'=sqlc.arg(skill)::text AND c.deployment_id=(SELECT d.id FROM deployments d
   WHERE d.app_id=sqlc.arg(app_id)::text::uuid AND d.deleted_at IS NULL AND d.status='live' AND d.traffic_percent>0
    AND d.scope IN ('','default','production') ORDER BY d.traffic_percent DESC, d.created_at DESC, d.id DESC LIMIT 1));

-- name: SoldSkills :many
-- The skills of an agent that other accounts reach only through the
-- marketplace. A suspended listing keeps its skill closed. An unpublished one
-- keeps it closed for an organization that still has the service enabled: its
-- allowance would otherwise open the skill for free.
SELECT l.id::text AS id, l.name, l.state, (r.content->>'skill')::text AS skill
 FROM market_listings l JOIN market_listing_revisions r ON r.listing_id=l.id AND r.revision=l.revision
 WHERE l.kind='agent' AND l.app_id=sqlc.arg(app_id)::text::uuid AND (l.state IN ('published','suspended')
  OR EXISTS (SELECT 1 FROM market_subscriptions s WHERE s.listing_id=l.id AND s.ended_at IS NULL AND s.buyer_org_id::text=sqlc.arg(org_id)::text))
 ORDER BY (l.state='unpublished'), l.id;

-- name: InsertServiceAllowance :one
-- Enabling the service is the organization's approval of its handoffs.
INSERT INTO agent_allowances (account_id,org_id,listing_id,approval,created_by)
SELECT sqlc.arg(account_id)::text::uuid,sqlc.arg(org_id)::text::uuid,l.id,'never',sqlc.narg(created_by)::text::uuid FROM agent_listings l
 WHERE l.id=sqlc.arg(listing_id)::text::uuid
ON CONFLICT (org_id,listing_id) WHERE revoked_at IS NULL DO NOTHING RETURNING id::text AS id;

-- name: AgentListingFor :one
SELECT l.id::text AS id FROM agent_listings l WHERE l.app_id=sqlc.arg(app_id)::text::uuid AND l.revoked_at IS NULL
 AND (l.public OR sqlc.arg(account_id)::text::uuid=ANY(l.accounts)) FOR SHARE;

-- name: SharedServiceAllowance :one
-- An allowance that another enabled service of the same agent created. One
-- that the organization made itself is not the marketplace's to end.
SELECT w.id::text AS id FROM agent_allowances w WHERE w.org_id=sqlc.arg(org_id)::text::uuid AND w.listing_id=sqlc.arg(listing_id)::text::uuid
 AND w.revoked_at IS NULL AND EXISTS (SELECT 1 FROM market_subscriptions s WHERE s.allowance_id=w.id AND s.ended_at IS NULL);

-- name: SetSubscriptionAllowance :exec
UPDATE market_subscriptions SET allowance_id=sqlc.arg(allowance_id)::text::uuid WHERE id=sqlc.arg(id)::text::uuid;

-- name: EndServiceAllowance :exec
UPDATE agent_allowances w SET revoked_at=now() WHERE w.id=sqlc.arg(id)::text::uuid AND w.revoked_at IS NULL
 AND NOT EXISTS (SELECT 1 FROM market_subscriptions s WHERE s.allowance_id=w.id AND s.ended_at IS NULL);

-- name: FinishedHandoffs :many
-- A handoff's market call has the handoff's own ID.
SELECT c.id::text AS id, h.state FROM market_calls c JOIN agent_handoffs h ON h.id=c.id
 WHERE c.state='reserved' AND h.finished_at IS NOT NULL
 AND (sqlc.arg(call_id)::text='' OR c.id::text=sqlc.arg(call_id)::text) ORDER BY c.expires_at LIMIT sqlc.arg(max_calls);

-- name: MissionSpend :many
-- What a mission's own account paid or reserved here, by the app that did
-- the work: handoffs to sold skills, and services its members called. Its
-- outside members pay for their own. A member's call that is admitted but not
-- yet made counts at its highest price. One statement reads both, so a call
-- made meanwhile is never missed.
WITH paid AS (
 SELECT t.handoff_id AS call_id, t.app_id, m.account_id AS payer, NULL::text AS caller, 0::bigint AS admitted
  FROM agent_mission_threads t JOIN agent_missions m ON m.id=t.mission_id
  WHERE t.mission_id=sqlc.arg(mission_id)::text::uuid AND t.handoff_id IS NOT NULL
 UNION
 SELECT w.market_call_id, NULL::uuid, NULL::uuid, w.app, CASE WHEN w.state='reserved' THEN w.max_millicents ELSE 0 END
  FROM agent_mission_work w WHERE w.mission_id=sqlc.arg(mission_id)::text::uuid AND w.market_call_id IS NOT NULL)
SELECT COALESCE(a.slug,paid.caller,'')::text AS app, sum(CASE WHEN c.id IS NULL THEN paid.admitted WHEN c.state='reserved' THEN c.reserved_millicents
  WHEN c.state='charged' THEN c.charged_millicents ELSE 0 END)::bigint AS millicents
 FROM paid LEFT JOIN market_calls c ON c.id=paid.call_id AND (paid.payer IS NULL OR c.buyer_account_id=paid.payer)
 LEFT JOIN market_listings l ON l.id=c.listing_id LEFT JOIN apps a ON a.id=COALESCE(paid.app_id,l.app_id)
 WHERE c.id IS NOT NULL OR paid.admitted>0 GROUP BY 1 ORDER BY 1;

-- name: SearchListings :many
-- With q empty every service matches. The most used come first.
SELECT l.id::text AS id, l.account_id::text AS account_id, p.handle, p.display_name, l.name, l.kind, a.slug AS app, r.content, pr.price,
 (SELECT count(*) FROM market_subscriptions s WHERE s.listing_id=l.id AND s.ended_at IS NULL)::bigint AS buyers
 FROM market_listings l JOIN market_publishers p ON p.account_id=l.account_id JOIN apps a ON a.id=l.app_id
 JOIN market_listing_revisions r ON r.listing_id=l.id AND r.revision=l.revision
 JOIN market_price_revisions pr ON pr.listing_id=l.id AND pr.revision=l.price_revision
 WHERE l.state='published' AND (sqlc.arg(kind)::text='' OR l.kind=sqlc.arg(kind)::text)
 AND (sqlc.arg(category)::text='' OR r.content->>'category'=sqlc.arg(category)::text)
 AND strpos(lower(p.handle||'/'||l.name||' '||COALESCE(r.content->>'title','')||' '||COALESCE(r.content->>'summary','')), lower(sqlc.arg(q)::text))>0
 ORDER BY buyers DESC, p.handle, l.name LIMIT sqlc.arg(max_rows) OFFSET sqlc.arg(skip_rows);

-- name: ListingMeasures :many
-- How the listings' settled calls went. Calls the platform lost say nothing
-- about the service. Latency leaves out background jobs and handoffs, which
-- settle some time after they end.
SELECT c.listing_id::text AS listing_id, count(*)::bigint AS calls,
 count(*) FILTER (WHERE c.outcome IN ('succeeded','disconnected'))::bigint AS succeeded,
 COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM c.settled_at-c.created_at)*1000) FILTER (WHERE j.call_id IS NULL AND l.kind<>'agent'),0)::bigint AS p50_ms,
 COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM c.settled_at-c.created_at)*1000) FILTER (WHERE j.call_id IS NULL AND l.kind<>'agent'),0)::bigint AS p95_ms
 FROM market_calls c JOIN market_listings l ON l.id=c.listing_id LEFT JOIN market_call_jobs j ON j.call_id=c.id
 WHERE c.listing_id=ANY(sqlc.arg(listing_ids)::text[]::uuid[]) AND c.created_at>=sqlc.arg(since)::timestamptz AND c.outcome IN ('succeeded','failed','disconnected')
 GROUP BY c.listing_id;

-- name: BuyerCalls :many
SELECT c.id::text AS id, c.state, c.outcome, c.tool, c.units, c.charged_millicents, c.created_at, c.settled_at
 FROM market_calls c JOIN market_subscriptions s ON s.id=c.subscription_id
 WHERE c.subscription_id=sqlc.arg(subscription_id)::text::uuid AND s.buyer_org_id=sqlc.arg(org_id)::text::uuid
 ORDER BY c.created_at DESC, c.id LIMIT sqlc.arg(max_rows);

-- name: PublisherCalls :many
SELECT c.id::text AS id, c.subscription_id::text AS subscription_id, c.state, c.outcome, c.tool, c.units, c.charged_millicents, c.created_at, c.settled_at
 FROM market_calls c JOIN market_listings l ON l.id=c.listing_id
 WHERE l.account_id=sqlc.arg(account_id)::text::uuid AND l.name=sqlc.arg(name)
 ORDER BY c.created_at DESC, c.id LIMIT sqlc.arg(max_rows);

-- name: ListingID :one
SELECT l.id::text AS id, l.account_id::text AS account_id FROM market_listings l JOIN market_publishers p ON p.account_id=l.account_id
 WHERE p.handle=sqlc.arg(handle) AND l.name=sqlc.arg(name);
