-- name: ProductControlOwnedApp :one
SELECT id FROM apps WHERE account_id=$1 AND id=$2 AND status<>'deleted' FOR SHARE;

-- name: ProductControlPutRevision :exec
INSERT INTO product_control_revisions(account_id,app_id,revision,spec)
VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING;

-- name: ProductControlSetHead :exec
INSERT INTO product_control_heads(account_id,app_id,revision) VALUES ($1,$2,$3)
ON CONFLICT(app_id) DO UPDATE SET revision=EXCLUDED.revision;

-- name: ProductControlGetHead :one
SELECT r.revision,r.spec FROM product_control_heads h
JOIN product_control_revisions r USING(app_id,revision)
WHERE h.account_id=$1 AND h.app_id=$2;

-- name: ProductControlGetRevision :one
SELECT spec FROM product_control_revisions WHERE account_id=$1 AND app_id=$2 AND revision=$3;

-- name: ProductControlManagedApp :one
SELECT EXISTS(SELECT 1 FROM product_control_heads WHERE account_id=$1 AND app_id=$2)::boolean;

-- name: ProductControlSetCustomer :exec
-- A change of revision or plan is appended to the plan history in the same
-- statement, so every writer records it (ADR-20261021154511). A customer
-- without a trial starts one when assigned a plan offering it, and keeps
-- any trial they had (ADR-20261021195901).
-- Reviewed assignments use the same effective time as their fee projection.
WITH timing AS (
  SELECT COALESCE(sqlc.narg(effective_at)::timestamptz, now()) AS at
), prior AS (
  SELECT c.revision, c.plan FROM product_control_customers c
  WHERE c.app_id=sqlc.arg(app_id)::uuid AND c.tenant_id=sqlc.arg(tenant_id)::uuid
), offer AS (
  SELECT COALESCE((v.spec->'plans'->(sqlc.arg(plan)::text)->>'trial_days')::int, 0) AS days FROM product_control_revisions v
  WHERE v.app_id=sqlc.arg(app_id)::uuid AND v.revision=sqlc.arg(revision)::text
), assigned AS (
  INSERT INTO product_control_customers(account_id,app_id,tenant_id,revision,plan,suspended,auth_organization_id,trial_starts_at,trial_ends_at)
  SELECT sqlc.arg(account_id)::uuid,sqlc.arg(app_id)::uuid,sqlc.arg(tenant_id)::uuid,sqlc.arg(revision)::text,sqlc.arg(plan)::text,
    sqlc.arg(suspended)::boolean,sqlc.narg(auth_organization_id)::uuid,
    CASE WHEN o.days > 0 THEN t.at END, CASE WHEN o.days > 0 THEN t.at + make_interval(hours => 24 * o.days) END
  FROM timing t LEFT JOIN offer o ON true
  ON CONFLICT(app_id,tenant_id) DO UPDATE
  SET revision=EXCLUDED.revision,plan=EXCLUDED.plan,suspended=EXCLUDED.suspended,auth_organization_id=EXCLUDED.auth_organization_id,
    trial_starts_at=COALESCE(product_control_customers.trial_starts_at,EXCLUDED.trial_starts_at),
    trial_ends_at=CASE WHEN product_control_customers.trial_starts_at IS NULL THEN EXCLUDED.trial_ends_at ELSE product_control_customers.trial_ends_at END
)
INSERT INTO product_control_plan_history(account_id,app_id,tenant_id,revision,plan,first_assignment,effective_at)
SELECT sqlc.arg(account_id)::uuid,sqlc.arg(app_id)::uuid,sqlc.arg(tenant_id)::uuid,sqlc.arg(revision)::text,sqlc.arg(plan)::text,NOT EXISTS(SELECT 1 FROM prior),t.at
FROM timing t
WHERE NOT EXISTS(SELECT 1 FROM prior p WHERE p.revision=sqlc.arg(revision)::text AND p.plan=sqlc.arg(plan)::text);

-- name: ProductControlMonthPlans :many
-- The assignments a customer held during a month, each from since until the
-- next one (null while still held), and whether it was their first ever
-- (ADR-20261021154511, ADR-20261021195901).
SELECT held.revision, held.plan, held.first_assignment, held.since, held.held_until
FROM (
  SELECT h.revision, h.plan, h.first_assignment, h.effective_at AS since,
    (lead(h.effective_at) OVER (ORDER BY h.effective_at, h.id))::timestamptz AS held_until
  FROM product_control_plan_history h
  WHERE h.account_id=sqlc.arg(account_id)::uuid AND h.app_id=sqlc.arg(app_id)::uuid AND h.tenant_id=sqlc.arg(tenant_id)::uuid
    AND h.effective_at < sqlc.arg(month_end)::timestamptz
) held
WHERE held.held_until IS NULL OR held.held_until > sqlc.arg(month_start)::timestamptz
ORDER BY held.since
LIMIT sqlc.arg(page_limit)::int;

-- name: ProductControlGetCustomer :one
SELECT revision,plan,suspended,auth_organization_id,trial_starts_at,trial_ends_at,payment_method_at,trial_resolved_at FROM product_control_customers WHERE account_id=$1 AND app_id=$2 AND tenant_id=$3;

-- name: ProductControlCustomerForUpdate :one
SELECT revision,plan,suspended,auth_organization_id,trial_starts_at,trial_ends_at,payment_method_at,trial_resolved_at FROM product_control_customers
WHERE account_id=$1 AND app_id=$2 AND tenant_id=$3 FOR UPDATE;

-- name: ProductControlSetTrialEnd :exec
-- Moves a running trial's end (ADR-20261021195901); the caller checked it
-- under the row lock.
UPDATE product_control_customers SET trial_ends_at=sqlc.arg(trial_ends_at)::timestamptz
WHERE account_id=sqlc.arg(account_id) AND app_id=sqlc.arg(app_id) AND tenant_id=sqlc.arg(tenant_id) AND trial_starts_at IS NOT NULL;

-- name: ProductControlSetPaymentMethod :exec
-- Records since when a payment method has been on file, or clears it
-- (ADR-20261022180921); the caller decided under the row lock.
UPDATE product_control_customers SET payment_method_at=sqlc.narg(payment_method_at)::timestamptz
WHERE account_id=sqlc.arg(account_id) AND app_id=sqlc.arg(app_id) AND tenant_id=sqlc.arg(tenant_id);

-- name: ProductControlUnresolvedTrials :many
-- Ended trials not resolved yet, oldest first, each with what its plan
-- requires in the customer's own revision and whether the customer was
-- assigned another plan after the trial ended (ADR-20261022180921). The
-- customers are locked; a concurrent step skips them.
SELECT c.account_id, c.app_id, c.tenant_id, c.revision, c.plan, c.trial_ends_at, c.payment_method_at,
  COALESCE((v.spec->'plans'->c.plan->>'requires_payment_method')::boolean, false)::boolean AS requires_payment_method,
  COALESCE(v.spec->'plans'->c.plan->>'fallback_plan', '')::text AS fallback_plan,
  EXISTS (SELECT 1 FROM product_control_plan_history h
    WHERE h.app_id=c.app_id AND h.tenant_id=c.tenant_id AND h.effective_at > c.trial_ends_at)::boolean AS changed_after_trial
FROM product_control_customers c
JOIN product_control_revisions v ON v.app_id=c.app_id AND v.revision=c.revision
JOIN apps a ON a.id=c.app_id AND a.account_id=c.account_id
WHERE c.trial_ends_at IS NOT NULL AND c.trial_resolved_at IS NULL AND c.trial_ends_at <= sqlc.arg(resolved_at)::timestamptz AND a.status<>'deleted'
AND NOT EXISTS (SELECT FROM product_control_customer_changes s
    WHERE s.account_id=c.account_id AND s.app_id=c.app_id AND s.tenant_id=c.tenant_id
      AND s.schedule_status='pending' AND s.scheduled_for < c.trial_ends_at)
ORDER BY c.trial_ends_at, c.tenant_id
LIMIT sqlc.arg(page_limit)::int
FOR UPDATE OF c SKIP LOCKED;

-- name: ProductControlResolveTrial :exec
-- Marks a customer's ended trial resolved, moving them to fallback_plan when
-- given (ADR-20261022180921), and records the outcome the inbox reports
-- (amendment 1).
UPDATE product_control_customers SET trial_resolved_at=sqlc.arg(resolved_at)::timestamptz, plan=COALESCE(sqlc.narg(fallback_plan)::text, plan),
  trial_outcome=sqlc.arg(trial_outcome)::text
WHERE account_id=sqlc.arg(account_id) AND app_id=sqlc.arg(app_id) AND tenant_id=sqlc.arg(tenant_id) AND trial_resolved_at IS NULL;

-- name: ProductControlAppendTrialFallback :exec
-- The fallback assignment takes effect at the trial's end, so no fee minute
-- after the trial is priced on the paid plan (ADR-20261022180921).
INSERT INTO product_control_plan_history(account_id,app_id,tenant_id,revision,plan,first_assignment,effective_at)
VALUES (sqlc.arg(account_id)::uuid,sqlc.arg(app_id)::uuid,sqlc.arg(tenant_id)::uuid,sqlc.arg(revision)::text,sqlc.arg(plan)::text,false,sqlc.arg(effective_at)::timestamptz);

-- name: ProductControlCustomerByAuthOrganization :one
SELECT tenant_id,revision,plan,suspended,auth_organization_id,trial_starts_at,trial_ends_at,payment_method_at,trial_resolved_at FROM product_control_customers c
JOIN apps a ON a.id=c.app_id AND a.account_id=c.account_id
WHERE c.account_id=$1 AND c.app_id=$2 AND c.auth_organization_id=$3 AND a.status<>'deleted';

-- name: ProductControlListCustomers :many
SELECT tenant_id,revision,plan,suspended,auth_organization_id,trial_starts_at,trial_ends_at,payment_method_at,trial_resolved_at FROM product_control_customers
WHERE account_id=$1 AND app_id=$2 AND tenant_id::text>sqlc.arg(cursor)::text
ORDER BY tenant_id::text LIMIT 101;

-- name: ProductControlCountStarts :one
SELECT count(*)::bigint FROM product_control_receipts
WHERE account_id=$1 AND app_id=$2 AND tenant_id=$3 AND feature=$4 AND period=$5;

-- name: ProductControlCountTrialStarts :one
-- A feature's starts admitted during the customer's trial, which count toward
-- no included starts (ADR-20261021195901).
SELECT count(*)::bigint FROM product_control_receipts
WHERE account_id=sqlc.arg(account_id) AND app_id=sqlc.arg(app_id) AND tenant_id=sqlc.arg(tenant_id) AND feature=sqlc.arg(feature) AND period=sqlc.arg(period)
  AND admitted_at >= sqlc.arg(trial_from)::timestamptz AND admitted_at < sqlc.arg(trial_until)::timestamptz;

-- name: ProductControlTrialStartsByFeature :many
SELECT feature, count(*)::bigint AS starts FROM product_control_receipts
WHERE account_id=sqlc.arg(account_id) AND app_id=sqlc.arg(app_id) AND tenant_id=sqlc.arg(tenant_id) AND period=sqlc.arg(period)
  AND admitted_at >= sqlc.arg(trial_from)::timestamptz AND admitted_at < sqlc.arg(trial_until)::timestamptz
GROUP BY feature ORDER BY feature;

-- name: ProductControlInsertReceipt :exec
INSERT INTO product_control_receipts(operation_id,account_id,app_id,tenant_id,revision,feature,plan,currency,period,unit_price_millicents,admitted_at,admission_evidence,
 max_units,usage_unit,usage_result_field,usage_price_millicents,included_units,customer_key_id)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18);

-- name: ProductControlSettleReceipt :exec
UPDATE product_control_receipts SET resolved_state=sqlc.arg(resolved_state), resolved_at=sqlc.arg(resolved_at),
succeeded_at=CASE WHEN sqlc.arg(resolved_state)::text='succeeded' THEN sqlc.arg(resolved_at) ELSE succeeded_at END,
units=sqlc.arg(units), units_reported=sqlc.arg(units_reported), units_capped=sqlc.arg(units_capped), usage_amount_millicents=sqlc.arg(usage_amount_millicents)
WHERE operation_id=sqlc.arg(operation_id) AND resolved_state='';

-- ADR-20261216100339: a usage feature's month at admission. Unsettled runs
-- hold their maximum and included allocation; succeeded runs what they
-- billed; failed, cancelled and waived runs nothing.
-- name: ProductControlUnitsInUse :one
SELECT coalesce(sum(CASE WHEN w.operation_id IS NOT NULL THEN 0 WHEN r.resolved_state='' THEN r.max_units WHEN r.resolved_state='succeeded' THEN r.units ELSE 0 END),0)::bigint AS units_in_use,
 coalesce(sum(CASE WHEN w.operation_id IS NOT NULL THEN 0 WHEN r.resolved_state='' THEN r.included_units WHEN r.resolved_state='succeeded' THEN least(r.units,r.included_units) ELSE 0 END),0)::bigint AS included_units_used
FROM product_control_receipts r LEFT JOIN product_control_waivers w USING(operation_id)
WHERE r.account_id=sqlc.arg(account_id) AND r.app_id=sqlc.arg(app_id) AND r.tenant_id=sqlc.arg(tenant_id) AND r.feature=sqlc.arg(feature) AND r.period=sqlc.arg(period) AND r.max_units>0;

-- name: ProductControlUnitsByFeature :many
SELECT r.feature,
 coalesce(sum(CASE WHEN w.operation_id IS NOT NULL THEN 0 WHEN r.resolved_state='' THEN r.max_units WHEN r.resolved_state='succeeded' THEN r.units ELSE 0 END),0)::bigint AS units_in_use,
 coalesce(sum(CASE WHEN w.operation_id IS NOT NULL THEN 0 WHEN r.resolved_state='' THEN r.included_units WHEN r.resolved_state='succeeded' THEN least(r.units,r.included_units) ELSE 0 END),0)::bigint AS included_units_used
FROM product_control_receipts r LEFT JOIN product_control_waivers w USING(operation_id)
WHERE r.account_id=$1 AND r.app_id=$2 AND r.tenant_id=$3 AND r.period=$4 AND r.max_units>0
GROUP BY r.feature ORDER BY r.feature;

-- name: ProductControlUsage :many
SELECT feature,revision,plan,count(*)::bigint AS starts,
count(succeeded_at)::bigint AS succeeded,
sum(CASE WHEN succeeded_at IS NOT NULL AND w.operation_id IS NULL THEN unit_price_millicents+usage_amount_millicents ELSE 0 END)::bigint AS amount_millicents,
coalesce(sum(CASE WHEN succeeded_at IS NOT NULL AND w.operation_id IS NULL THEN units ELSE 0 END),0)::bigint AS units,
coalesce(sum(CASE WHEN succeeded_at IS NOT NULL AND w.operation_id IS NULL THEN usage_amount_millicents ELSE 0 END),0)::bigint AS usage_amount_millicents
FROM product_control_receipts r LEFT JOIN product_control_waivers w USING(operation_id)
WHERE r.account_id=$1 AND r.app_id=$2 AND r.tenant_id=$3 AND r.period=$4
GROUP BY feature,revision,plan ORDER BY feature,revision,plan;

-- name: ProductControlLiveDefinition :one
SELECT od.id::text FROM customer_operation_definitions od
JOIN deployments d ON d.id=od.deployment_id AND d.app_id=od.app_id AND d.scope=od.scope
JOIN apps a ON a.id=d.app_id AND a.account_id=od.account_id
WHERE od.account_id=$1 AND od.app_id=$2 AND od.scope=$3 AND od.name=$4
AND a.status<>'deleted' AND d.status='live' AND d.traffic_percent=100
AND NOT EXISTS(SELECT 1 FROM deployments sibling WHERE sibling.app_id=d.app_id
 AND sibling.scope=d.scope AND sibling.id<>d.id AND sibling.status='live' AND sibling.traffic_percent>0);

-- name: ProductControlGetReceipt :one
SELECT r.*,w.reason AS waiver_reason,w.created_at AS waived_at,o.record AS operation_record FROM product_control_receipts r
JOIN apps a ON a.id=r.app_id AND a.account_id=r.account_id
LEFT JOIN product_control_waivers w USING(operation_id)
LEFT JOIN customer_operations o ON o.id=r.operation_id AND o.account_id=r.account_id
 AND o.app_id=r.app_id AND o.platform_tenant_id=r.tenant_id
WHERE r.account_id=$1 AND r.app_id=$2 AND r.operation_id=$3 AND a.status<>'deleted';

-- name: ProductControlRecordCapNotice :exec
-- ADR-20261217075549: the first refusal of a month by a plan or key cap;
-- the insert's trigger publishes product.cap_reached.
INSERT INTO product_control_cap_notices(id,account_id,app_id,tenant_id,feature,kind,period,customer_key_id,limit_value)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (id) DO NOTHING;

-- The product whose customer MCP server a public host serves
-- (ADR-20261223083954): the app named slug, or the owner of the verified
-- custom domain host, when its current catalog has an mcp block. A domain
-- bound to one project environment is not the product's own address. The
-- owner's account lets the edge decide the product_control flag for it.
-- name: ReadPublicHostProductMCP :one
SELECT a.slug::text AS slug, coalesce(nullif(r.spec->'mcp'->>'path',''),'/mcp')::text AS path, a.account_id::text AS account_id
FROM apps a
JOIN product_control_heads h ON h.app_id=a.id
JOIN product_control_revisions r ON r.app_id=h.app_id AND r.revision=h.revision
WHERE a.status<>'deleted' AND jsonb_typeof(r.spec->'mcp')='object' AND coalesce(r.spec->>'auth_app','')<>''
 AND (a.slug=nullif(sqlc.arg(slug)::text,'')
  OR a.id=(SELECT d.app_id FROM custom_domains d WHERE nullif(sqlc.arg(host)::text,'') IS NOT NULL
   AND d.domain::text=lower(sqlc.arg(host)::text) AND d.verified_at IS NOT NULL AND d.environment_id IS NULL LIMIT 1))
ORDER BY a.slug=nullif(sqlc.arg(slug)::text,'') DESC LIMIT 1;
