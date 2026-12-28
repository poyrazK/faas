-- name: EnsureLink :one
INSERT INTO referral_links(code,owner_id,kind,share_code) VALUES ($1,$2,$3,$4)
ON CONFLICT (owner_id,kind) DO UPDATE SET share_code=COALESCE(referral_links.share_code,EXCLUDED.share_code)
RETURNING *;

-- name: GetLink :one
SELECT l.* FROM referral_links l JOIN accounts a ON a.id=l.owner_id
WHERE l.share_code=$1 AND a.status='active';

-- name: OwnLink :one
SELECT * FROM referral_links WHERE owner_id=$1 AND kind=$2;

-- name: SetLinkActive :execrows
UPDATE referral_links SET active=$1
WHERE share_code=$2 AND (owner_id=sqlc.arg(owner_id)::uuid OR sqlc.arg(all_owners)::boolean);

-- name: AttributeSignup :execrows
INSERT INTO referral_attributions(account_id,code,currency,customer_reward_cents,referred_reward_cents,commission_bps,hold_days,conversion_days)
SELECT sqlc.arg(account_id)::uuid,l.code,sqlc.arg(currency)::text,
 sqlc.arg(customer_reward_cents)::bigint,sqlc.arg(referred_reward_cents)::bigint,
 CASE WHEN l.kind='sales' THEN COALESCE((SELECT g.commission_bps FROM sales_commission_agreements g
  WHERE g.account_id=l.owner_id AND g.effective_from<=now() ORDER BY g.effective_from DESC,g.created_at DESC LIMIT 1),sqlc.arg(commission_bps)::integer)
  ELSE sqlc.arg(commission_bps)::integer END,
 sqlc.arg(hold_days)::integer,sqlc.arg(conversion_days)::integer
FROM referral_links l JOIN accounts a ON a.id=l.owner_id
WHERE l.share_code=sqlc.arg(code)::text AND l.active AND a.status='active' AND l.owner_id<>sqlc.arg(account_id)::uuid
ON CONFLICT (account_id) DO NOTHING;

-- name: RecordReferralPayment :exec
UPDATE referral_attributions r
SET first_paid_invoice_id=i.id,first_paid_at=now()
FROM invoices i
WHERE i.id=sqlc.arg(invoice_id)::uuid AND i.account_id=r.account_id
 AND i.status='paid' AND i.amount_paid_cents>0 AND r.first_paid_at IS NULL AND NOT i.details ? 'ai_credit_pack'
 AND now()<=r.created_at+make_interval(days=>r.conversion_days)
 AND (r.attribution_source='signup' OR
  (i.created_at>=r.created_at AND NOT EXISTS (
   SELECT 1 FROM invoices previous WHERE previous.account_id=r.account_id AND previous.id<>i.id AND NOT previous.details ? 'ai_credit_pack'
    AND (previous.amount_paid_cents>0 OR previous.amount_refunded_cents>0 OR previous.amount_refund_pending_cents>0))));

-- name: LockReferralBillingAccount :exec
SELECT pg_advisory_xact_lock(hashtextextended('gregale:referral:first-purchase:'||sqlc.arg(account_id)::uuid::text,0));

-- name: CheckoutReferralState :one
SELECT a.plan,a.status,COALESCE(a.stripe_subscription_item,'')::text AS subscription,
 (r.account_id IS NOT NULL)::boolean AS attributed,COALESCE(l.share_code,'')::text AS code,
 COALESCE(l.kind,'')::text AS kind,
 EXISTS (SELECT 1 FROM invoices i WHERE i.account_id=a.id AND NOT i.details ? 'ai_credit_pack'
  AND (i.amount_paid_cents>0 OR i.amount_refunded_cents>0 OR i.amount_refund_pending_cents>0))::boolean AS paid
FROM accounts a LEFT JOIN referral_attributions r ON r.account_id=a.id
 LEFT JOIN referral_links l ON l.code=r.code
WHERE a.id=sqlc.arg(account_id)::uuid;

-- name: AttributeCheckout :execrows
INSERT INTO referral_attributions(account_id,code,currency,customer_reward_cents,referred_reward_cents,commission_bps,hold_days,conversion_days,attribution_source,subject_kind,selected_by)
SELECT sqlc.arg(account_id)::uuid,l.code,sqlc.arg(currency)::text,
 sqlc.arg(customer_reward_cents)::bigint,sqlc.arg(referred_reward_cents)::bigint,
 COALESCE((SELECT g.commission_bps FROM sales_commission_agreements g
  WHERE g.account_id=l.owner_id AND g.effective_from<=now() ORDER BY g.effective_from DESC,g.created_at DESC LIMIT 1),sqlc.arg(commission_bps)::integer),
 sqlc.arg(hold_days)::integer,sqlc.arg(conversion_days)::integer,'checkout',
 sqlc.arg(subject_kind)::text,sqlc.narg(selected_by)::uuid
FROM referral_links l JOIN accounts owner ON owner.id=l.owner_id
WHERE l.share_code=sqlc.arg(code)::text AND l.kind='sales' AND l.active
 AND owner.status='active' AND owner.email_verified_at IS NOT NULL AND owner.mfa_enrolled_at IS NOT NULL
 AND lower(owner.email)=ANY(sqlc.arg(member_emails)::text[]) AND l.owner_id<>sqlc.arg(account_id)::uuid
 AND l.owner_id IS DISTINCT FROM sqlc.narg(selected_by)::uuid
ON CONFLICT (account_id) DO NOTHING;

-- name: ListReferrals :many
SELECT v.*,r.attribution_source FROM sales_referral_overview v
JOIN referral_attributions r ON r.account_id=v.account_id
WHERE (v.owner_id=sqlc.arg(owner_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(kind)::text='' OR v.kind=sqlc.arg(kind)::text)
 AND v.account_id>sqlc.arg(after_id)::uuid
ORDER BY v.account_id LIMIT sqlc.arg(row_limit)::integer;

-- name: ReferralSummary :many
-- A sale is a paid first invoice that was not refunded or paid in another
-- currency; "this month" is the calendar month in UTC of that first payment.
SELECT v.kind,v.currency,count(*)::bigint AS signups,
 count(*) FILTER (WHERE v.paid)::bigint AS paid,
 count(*) FILTER (WHERE v.reward_status='eligible')::bigint AS eligible,
 COALESCE(sum(v.reward_cents) FILTER (WHERE v.reward_status='eligible'),0)::bigint AS reward_cents,
 COALESCE(sum(v.paid_cents) FILTER (WHERE v.paid AND v.reward_status NOT IN ('reversed','currency_mismatch')),0)::bigint AS paid_cents,
 count(*) FILTER (WHERE v.paid AND v.reward_status NOT IN ('reversed','currency_mismatch'))::bigint AS sales,
 count(*) FILTER (WHERE v.paid AND v.reward_status NOT IN ('reversed','currency_mismatch')
  AND r.first_paid_at>=date_trunc('month',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')::bigint AS sales_this_month,
 COALESCE(sum(v.paid_cents) FILTER (WHERE v.paid AND v.reward_status NOT IN ('reversed','currency_mismatch')
  AND r.first_paid_at>=date_trunc('month',now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),0)::bigint AS paid_this_month_cents
FROM sales_referral_overview v
JOIN referral_attributions r ON r.account_id=v.account_id
WHERE (v.owner_id=sqlc.arg(owner_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(kind)::text='' OR v.kind=sqlc.arg(kind)::text)
GROUP BY v.kind,v.currency ORDER BY v.kind,v.currency;

-- name: UpdateLead :execrows
UPDATE referral_attributions r SET stage=$1,note=$2,follow_up=$3,updated_by=$4,updated_at=now()
FROM referral_links l
WHERE r.code=l.code AND r.account_id=$5
 AND (l.owner_id=sqlc.arg(owner_id)::uuid OR sqlc.arg(all_owners)::boolean);

-- name: SalesTeam :many
SELECT id,email FROM accounts
WHERE lower(email)=ANY(sqlc.arg(emails)::text[]) AND status='active'
 AND email_verified_at IS NOT NULL AND mfa_enrolled_at IS NOT NULL
ORDER BY lower(email),id;

-- name: ListProspects :many
SELECT l.*,a.email AS owner_email,
 EXISTS(SELECT 1 FROM sales_referral_overview v WHERE v.owner_id=l.owner_id AND v.kind='sales' AND lower(v.email)=l.email) AS registered,
 EXISTS(SELECT 1 FROM sales_referral_overview v WHERE v.owner_id=l.owner_id AND v.kind='sales' AND lower(v.email)=l.email AND v.paid) AS paid
FROM sales_leads l JOIN accounts a ON a.id=l.owner_id
WHERE (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
 AND (sqlc.arg(stage)::text='' OR l.stage=sqlc.arg(stage)::text)
 AND position(lower(sqlc.arg(search)::text) in lower(l.name||' '||l.email||' '||l.company))>0
 AND (sqlc.arg(after_id)::uuid='00000000-0000-0000-0000-000000000000'::uuid OR l.id<sqlc.arg(after_id)::uuid)
ORDER BY l.id DESC LIMIT sqlc.arg(row_limit)::integer;

-- name: ProspectCounts :many
SELECT stage,count(*)::bigint AS count FROM sales_leads l
WHERE (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
 AND position(lower(sqlc.arg(search)::text) in lower(l.name||' '||l.email||' '||l.company))>0
GROUP BY stage ORDER BY stage;

-- name: CreateProspect :one
INSERT INTO sales_leads(id,owner_id,name,email,company,stage,note,created_by,updated_by)
SELECT sqlc.arg(id),a.id,sqlc.arg(name),sqlc.arg(email),sqlc.arg(company),sqlc.arg(stage),sqlc.arg(note),sqlc.arg(actor_id),sqlc.arg(actor_id)
FROM accounts a WHERE a.id=sqlc.arg(owner_id) AND a.status='active' AND a.email_verified_at IS NOT NULL AND a.mfa_enrolled_at IS NOT NULL
 AND (a.id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
RETURNING id;

-- name: UpdateProspect :one
UPDATE sales_leads l SET name=sqlc.arg(name),email=sqlc.arg(email),company=sqlc.arg(company),stage=sqlc.arg(stage),note=sqlc.arg(note),
 owner_id=sqlc.arg(owner_id),updated_by=sqlc.arg(actor_id),updated_at=now(),version=version+1
WHERE l.id=sqlc.arg(id) AND l.version=sqlc.arg(version)
 AND (sqlc.arg(owner_id)::uuid=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND EXISTS(SELECT 1 FROM accounts a WHERE a.id=sqlc.arg(owner_id) AND a.status='active' AND a.email_verified_at IS NOT NULL AND a.mfa_enrolled_at IS NOT NULL)
RETURNING id;

-- name: DeleteProspect :execrows
DELETE FROM sales_leads WHERE id=sqlc.arg(id) AND version=sqlc.arg(version)
 AND (owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean);

-- name: ListSalesTasks :many
SELECT t.id,t.lead_id,t.title,t.due_on,t.completed_at,t.version,l.name AS lead_name,l.email AS lead_email,l.owner_id,a.email AS owner_email
FROM sales_tasks t JOIN sales_leads l ON l.id=t.lead_id JOIN accounts a ON a.id=l.owner_id
WHERE (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
 AND (sqlc.arg(status)::text='all' OR (sqlc.arg(status)::text='done')=(t.completed_at IS NOT NULL))
 AND (sqlc.arg(due_filter)::text='all'
  OR (sqlc.arg(due_filter)::text='overdue' AND t.completed_at IS NULL AND t.due_on<sqlc.arg(on_date)::date)
  OR (sqlc.arg(due_filter)::text='today' AND t.due_on=sqlc.arg(on_date)::date)
  OR (sqlc.arg(due_filter)::text='upcoming' AND t.due_on>sqlc.arg(on_date)::date))
 AND (t.due_on,t.id)>(sqlc.arg(after_date)::date,sqlc.arg(after_id)::uuid)
ORDER BY t.due_on,t.id LIMIT sqlc.arg(row_limit)::integer;

-- name: SalesTaskCounts :one
SELECT count(*)::bigint AS open,
 count(*) FILTER(WHERE t.due_on=sqlc.arg(on_date)::date)::bigint AS today,
 count(*) FILTER(WHERE t.due_on<sqlc.arg(on_date)::date)::bigint AS overdue
FROM sales_tasks t JOIN sales_leads l ON l.id=t.lead_id
WHERE t.completed_at IS NULL AND (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text);

-- name: CreateSalesTask :one
INSERT INTO sales_tasks(id,lead_id,title,due_on,created_by,updated_by)
SELECT sqlc.arg(id),l.id,sqlc.arg(title),sqlc.arg(due_on),sqlc.arg(actor_id),sqlc.arg(actor_id)
FROM sales_leads l WHERE l.id=sqlc.arg(lead_id)
 AND (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
RETURNING id;

-- name: UpdateSalesTask :one
UPDATE sales_tasks t SET title=sqlc.arg(title),due_on=sqlc.arg(due_on),
 completed_at=CASE WHEN sqlc.arg(done)::boolean THEN COALESCE(t.completed_at,now()) ELSE NULL END,
 updated_by=sqlc.arg(actor_id),updated_at=now(),version=t.version+1
FROM sales_leads l WHERE l.id=t.lead_id AND t.id=sqlc.arg(id) AND t.version=sqlc.arg(version)
 AND (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
RETURNING t.id;

-- name: SalesReportClock :one
SELECT transaction_timestamp()::timestamptz AS observed_at;

-- name: SalesReportComparison :many
WITH owners AS (
 SELECT id FROM accounts WHERE lower(email)=ANY(sqlc.arg(member_emails)::text[])
  AND status='active' AND email_verified_at IS NOT NULL AND mfa_enrolled_at IS NOT NULL
 UNION SELECT owner_id FROM sales_leads
 UNION SELECT owner_id FROM referral_links WHERE kind='sales'
), leads AS (
 SELECT owner_id,count(*)::bigint AS total,
 count(*) FILTER(WHERE stage='new')::bigint AS new,
 count(*) FILTER(WHERE stage='contacted')::bigint AS contacted,
 count(*) FILTER(WHERE stage='qualified')::bigint AS qualified,
 count(*) FILTER(WHERE stage='demo')::bigint AS demo,
 count(*) FILTER(WHERE stage='won')::bigint AS won,
 count(*) FILTER(WHERE stage='lost')::bigint AS lost
 FROM sales_leads
 WHERE (created_at AT TIME ZONE sqlc.arg(report_timezone)::text)::date BETWEEN sqlc.arg(from_date)::date AND sqlc.arg(to_date)::date
  AND (sqlc.arg(owner_filter)::text='' OR owner_id::text=sqlc.arg(owner_filter)::text)
 GROUP BY owner_id
), conversions AS (
 SELECT l.owner_id,count(*)::bigint AS signups,
 count(*) FILTER(WHERE r.first_paid_at IS NOT NULL)::bigint AS first_payments,
 floor(avg(extract(epoch FROM (r.first_paid_at-r.created_at))) FILTER(WHERE r.first_paid_at>=r.created_at))::bigint AS avg_first_payment_seconds,
 count(*) FILTER(WHERE r.first_paid_at IS NOT NULL AND i.id IS NULL)::bigint AS missing_invoices
 FROM referral_attributions r JOIN referral_links l ON l.code=r.code
 LEFT JOIN invoices i ON i.id=r.first_paid_invoice_id AND i.account_id=r.account_id
 WHERE l.kind='sales' AND (r.created_at AT TIME ZONE sqlc.arg(report_timezone)::text)::date BETWEEN sqlc.arg(from_date)::date AND sqlc.arg(to_date)::date
  AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
 GROUP BY l.owner_id
)
SELECT a.id,a.email,
 COALESCE(lower(a.email)=ANY(sqlc.arg(member_emails)::text[]) AND a.status='active' AND a.email_verified_at IS NOT NULL AND a.mfa_enrolled_at IS NOT NULL,false)::boolean AS current_member,
 COALESCE(l.total,0)::bigint AS total,COALESCE(l.new,0)::bigint AS new,COALESCE(l.contacted,0)::bigint AS contacted,
 COALESCE(l.qualified,0)::bigint AS qualified,COALESCE(l.demo,0)::bigint AS demo,COALESCE(l.won,0)::bigint AS won,COALESCE(l.lost,0)::bigint AS lost,
 COALESCE(c.signups,0)::bigint AS signups,COALESCE(c.first_payments,0)::bigint AS first_payments,
 c.avg_first_payment_seconds,COALESCE(c.missing_invoices,0)::bigint AS missing_invoices
FROM owners o JOIN accounts a ON a.id=o.id
LEFT JOIN leads l ON l.owner_id=o.id LEFT JOIN conversions c ON c.owner_id=o.id
ORDER BY lower(a.email),a.id;

-- name: SalesReportCollections :many
SELECT l.owner_id,i.currency,count(*)::bigint AS invoices,
 sum(i.amount_paid_cents)::bigint AS paid_cents,
 sum(i.amount_refunded_cents)::bigint AS refunded_cents,
 sum(i.amount_refund_pending_cents)::bigint AS pending_refund_cents,
 sum(GREATEST(i.amount_paid_cents-i.amount_refunded_cents-i.amount_refund_pending_cents,0))::bigint AS retained_cents
FROM referral_attributions r JOIN referral_links l ON l.code=r.code
JOIN invoices i ON i.id=r.first_paid_invoice_id AND i.account_id=r.account_id
WHERE l.kind='sales' AND r.first_paid_at IS NOT NULL
 AND (r.created_at AT TIME ZONE sqlc.arg(report_timezone)::text)::date BETWEEN sqlc.arg(from_date)::date AND sqlc.arg(to_date)::date
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
GROUP BY l.owner_id,i.currency ORDER BY l.owner_id,i.currency;

-- name: LockSalesIntake :one
INSERT INTO sales_intake_routing(id) VALUES(1)
ON CONFLICT(id) DO UPDATE SET id=EXCLUDED.id RETURNING last_owner_id;
-- name: AdvanceSalesIntake :exec
UPDATE sales_intake_routing SET last_owner_id=$1 WHERE id=1;
-- name: PurgeIntakeReceipts :exec
DELETE FROM sales_intake_receipts WHERE nonce IN (SELECT nonce FROM sales_intake_receipts WHERE expires_at<now() ORDER BY expires_at LIMIT sqlc.arg(purge_limit));
-- name: ClaimIntakeReceipt :execrows
INSERT INTO sales_intake_receipts(nonce,expires_at) VALUES($1,$2) ON CONFLICT DO NOTHING;
-- name: ActiveSalesInquiry :one
SELECT * FROM sales_inquiries WHERE email=$1 AND status<>'closed' FOR UPDATE;
-- name: SalesInquiryByID :one
SELECT * FROM sales_inquiries WHERE id=$1 FOR UPDATE;
-- name: SalesInquiryLeads :many
SELECT id,owner_id,email FROM sales_leads WHERE email=$1 ORDER BY id FOR UPDATE;
-- name: IntakeLead :one
SELECT id,owner_id,email FROM sales_leads WHERE id=$1 FOR UPDATE;
-- name: IntakeTaskOpen :one
SELECT EXISTS(SELECT 1 FROM sales_tasks WHERE id=$1 AND completed_at IS NULL)::boolean;
-- name: CreateIntakeLead :one
INSERT INTO sales_leads(id,owner_id,name,email,company,note) VALUES($1,$2,$3,$4,$5,$6)
ON CONFLICT(owner_id,email) DO UPDATE SET email=sales_leads.email RETURNING id;
-- name: CreateIntakeTask :one
INSERT INTO sales_tasks(id,lead_id,title,due_on) VALUES($1,$2,$3,$4) RETURNING id;
-- name: InsertSalesInquiry :exec
INSERT INTO sales_inquiries(id,name,email,company,intent,message,requested_code,status,reason,lead_id,task_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11);
-- name: RepeatSalesInquiry :exec
UPDATE sales_inquiries SET latest_message=$2,repeat_count=repeat_count+1,last_received_at=now(),updated_at=now(),version=version+1 WHERE id=$1;
-- name: RouteSalesInquiry :exec
UPDATE sales_inquiries SET status=$2,reason=$3,lead_id=$4,task_id=$5,updated_at=now(),version=version+1 WHERE id=$1;
-- name: CloseSalesInquiry :execrows
UPDATE sales_inquiries i SET status='closed',updated_at=now(),version=version+1
WHERE i.id=$1 AND i.version=$2 AND i.status<>'closed'
 AND (sqlc.arg(all_owners)::boolean OR (i.status<>'pending' AND EXISTS(SELECT 1 FROM sales_leads l WHERE l.id=i.lead_id AND l.owner_id=sqlc.arg(actor_id)::uuid)));
-- name: ListSalesInquiries :many
SELECT i.*,COALESCE(l.owner_id,'00000000-0000-0000-0000-000000000000'::uuid)::uuid AS owner_id,COALESCE(a.email,'')::text AS owner_email,
 CASE WHEN i.status='assigned' AND l.id IS NULL THEN 'pending' ELSE i.status END::text AS effective_status
FROM sales_inquiries i LEFT JOIN sales_leads l ON l.id=i.lead_id LEFT JOIN accounts a ON a.id=l.owner_id
WHERE (sqlc.arg(all_owners)::boolean OR (i.status<>'pending' AND l.owner_id=sqlc.arg(actor_id)::uuid))
 AND (sqlc.arg(status_filter)::text='' OR (CASE WHEN i.status='assigned' AND l.id IS NULL THEN 'pending' ELSE i.status END)=sqlc.arg(status_filter)::text)
 AND (sqlc.arg(after_id)::uuid='00000000-0000-0000-0000-000000000000' OR i.id<sqlc.arg(after_id)::uuid)
ORDER BY i.id DESC LIMIT sqlc.arg(row_limit);

-- name: ActivityLead :one
SELECT l.*,a.email AS owner_email FROM sales_leads l JOIN accounts a ON a.id=l.owner_id
WHERE l.id=sqlc.arg(lead_id) AND (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean);
-- name: LockActivityLead :one
SELECT id,version FROM sales_leads
WHERE id=sqlc.arg(lead_id) AND (owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean) FOR UPDATE;
-- name: ActivityByID :one
SELECT * FROM sales_activities WHERE id=$1;
-- name: InsertSalesActivity :exec
INSERT INTO sales_activities(id,lead_id,actor_id,kind,summary,outcome,next_step,occurred_at,follow_up_title,follow_up_on,task_id)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11);
-- name: ListSalesActivities :many
SELECT e.*,COALESCE(a.email,'')::text AS actor_email
FROM sales_activities e JOIN sales_leads l ON l.id=e.lead_id LEFT JOIN accounts a ON a.id=e.actor_id
WHERE e.lead_id=sqlc.arg(lead_id) AND (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(after_id)::uuid='00000000-0000-0000-0000-000000000000' OR (e.occurred_at,e.id)<(sqlc.arg(after_at)::timestamptz,sqlc.arg(after_id)::uuid))
ORDER BY e.occurred_at DESC,e.id DESC LIMIT sqlc.arg(row_limit)::integer;

-- name: ListLeadAlerts :many
WITH attention AS (
 SELECT l.*,a.email AS owner_email,COALESCE(c.at,l.created_at)::timestamptz AS last_contact_at,(c.at IS NOT NULL)::boolean AS has_contact,
 (l.stage IN ('new','contacted','qualified','demo') AND COALESCE(c.at,l.created_at)<=sqlc.arg(as_of)::timestamptz-make_interval(days=>sqlc.arg(stale_days)::integer))::boolean AS stale,
 t.overdue_tasks,t.earliest_due_on
 FROM sales_leads l JOIN accounts a ON a.id=l.owner_id
 LEFT JOIN LATERAL (SELECT max(occurred_at) AS at FROM sales_activities WHERE lead_id=l.id AND kind IN ('call','email','demo') AND occurred_at<=sqlc.arg(as_of)::timestamptz) c ON true
 CROSS JOIN LATERAL (SELECT count(*)::bigint AS overdue_tasks,min(due_on)::date AS earliest_due_on FROM sales_tasks WHERE lead_id=l.id AND completed_at IS NULL AND due_on<sqlc.arg(on_date)::date) t
 WHERE (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
)
SELECT id,name,email,company,stage,owner_id,owner_email,last_contact_at,has_contact,stale,overdue_tasks,earliest_due_on FROM attention
WHERE (stale OR overdue_tasks>0)
 AND (sqlc.arg(kind_filter)::text='all' OR (sqlc.arg(kind_filter)::text='stale' AND stale) OR (sqlc.arg(kind_filter)::text='overdue' AND overdue_tasks>0))
 AND (sqlc.arg(after_id)::uuid='00000000-0000-0000-0000-000000000000' OR id<sqlc.arg(after_id)::uuid)
ORDER BY id DESC LIMIT sqlc.arg(row_limit)::integer;

-- name: LeadAlertCounts :one
WITH attention AS (
 SELECT l.*,a.email AS owner_email,COALESCE(c.at,l.created_at)::timestamptz AS last_contact_at,(c.at IS NOT NULL)::boolean AS has_contact,
 (l.stage IN ('new','contacted','qualified','demo') AND COALESCE(c.at,l.created_at)<=sqlc.arg(as_of)::timestamptz-make_interval(days=>sqlc.arg(stale_days)::integer))::boolean AS stale,
 t.overdue_tasks,t.earliest_due_on
 FROM sales_leads l JOIN accounts a ON a.id=l.owner_id
 LEFT JOIN LATERAL (SELECT max(occurred_at) AS at FROM sales_activities WHERE lead_id=l.id AND kind IN ('call','email','demo') AND occurred_at<=sqlc.arg(as_of)::timestamptz) c ON true
 CROSS JOIN LATERAL (SELECT count(*)::bigint AS overdue_tasks,min(due_on)::date AS earliest_due_on FROM sales_tasks WHERE lead_id=l.id AND completed_at IS NULL AND due_on<sqlc.arg(on_date)::date) t
 WHERE (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
)
SELECT count(*) FILTER(WHERE stale OR overdue_tasks>0)::bigint AS leads,
 count(*) FILTER(WHERE stale)::bigint AS stale,
 count(*) FILTER(WHERE overdue_tasks>0)::bigint AS overdue_leads,
 COALESCE(sum(overdue_tasks),0)::bigint AS overdue_tasks FROM attention;

-- name: LockProspectOutcome :one
SELECT id,stage,version FROM sales_leads
WHERE id=sqlc.arg(lead_id) AND (owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean) FOR UPDATE;
-- name: InsertSalesOutcome :exec
INSERT INTO sales_outcomes(id,lead_id,lead_version,stage,reason,note,actor_id,owner_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8);
-- name: GetQualification :one
SELECT * FROM sales_qualifications WHERE lead_id=$1;
-- name: LatestSalesOutcome :one
SELECT * FROM sales_outcomes WHERE lead_id=$1 ORDER BY lead_version DESC LIMIT 1;
-- name: InsertQualification :exec
INSERT INTO sales_qualifications(lead_id,use_case,workload,decision_maker,buying_timeline,decision_on,priority,product_fit,blocker,updated_by)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10);
-- name: UpdateQualification :execrows
UPDATE sales_qualifications SET use_case=$2,workload=$3,decision_maker=$4,buying_timeline=$5,decision_on=$6,priority=$7,product_fit=$8,blocker=$9,updated_by=$10,updated_at=now(),version=version+1
WHERE lead_id=$1 AND version=$11;

-- name: QualificationGaps :many
WITH pipeline AS (
 SELECT l.*,a.email AS owner_email,COALESCE(q.use_case,'')::text AS use_case,COALESCE(q.workload,'')::text AS workload,
 COALESCE(q.decision_maker,'')::text AS decision_maker,COALESCE(q.buying_timeline,'unknown')::text AS buying_timeline,
 (CASE WHEN COALESCE(q.use_case,'')<>'' THEN 1 ELSE 0 END+CASE WHEN COALESCE(q.workload,'')<>'' THEN 1 ELSE 0 END+
 CASE WHEN COALESCE(q.decision_maker,'')<>'' THEN 1 ELSE 0 END+CASE WHEN COALESCE(q.buying_timeline,'unknown')<>'unknown' THEN 1 ELSE 0 END)::integer AS captured,
 o.reason AS close_reason,o.stage AS close_stage
 FROM sales_leads l JOIN accounts a ON a.id=l.owner_id LEFT JOIN sales_qualifications q ON q.lead_id=l.id
 LEFT JOIN LATERAL (SELECT stage,reason FROM sales_outcomes WHERE lead_id=l.id ORDER BY lead_version DESC LIMIT 1) o ON true
 WHERE (sqlc.arg(all_owners)::boolean OR l.owner_id=sqlc.arg(actor_id)::uuid)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
)
SELECT id,name,email,stage,owner_id,owner_email,captured,use_case,workload,decision_maker,buying_timeline FROM pipeline
WHERE stage IN ('new','contacted','qualified','demo') AND captured<4
 AND (sqlc.arg(after_id)::uuid='00000000-0000-0000-0000-000000000000' OR id<sqlc.arg(after_id)::uuid)
ORDER BY id DESC LIMIT sqlc.arg(row_limit)::integer;

-- name: QualificationCounts :one
WITH pipeline AS (
 SELECT l.*,a.email AS owner_email,COALESCE(q.use_case,'')::text AS use_case,COALESCE(q.workload,'')::text AS workload,
 COALESCE(q.decision_maker,'')::text AS decision_maker,COALESCE(q.buying_timeline,'unknown')::text AS buying_timeline,
 (CASE WHEN COALESCE(q.use_case,'')<>'' THEN 1 ELSE 0 END+CASE WHEN COALESCE(q.workload,'')<>'' THEN 1 ELSE 0 END+
 CASE WHEN COALESCE(q.decision_maker,'')<>'' THEN 1 ELSE 0 END+CASE WHEN COALESCE(q.buying_timeline,'unknown')<>'unknown' THEN 1 ELSE 0 END)::integer AS captured,
 o.reason AS close_reason,o.stage AS close_stage
 FROM sales_leads l JOIN accounts a ON a.id=l.owner_id LEFT JOIN sales_qualifications q ON q.lead_id=l.id
 LEFT JOIN LATERAL (SELECT stage,reason FROM sales_outcomes WHERE lead_id=l.id ORDER BY lead_version DESC LIMIT 1) o ON true
 WHERE (sqlc.arg(all_owners)::boolean OR l.owner_id=sqlc.arg(actor_id)::uuid)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
)
SELECT count(*) FILTER(WHERE stage IN ('new','contacted','qualified','demo'))::bigint AS open,
 count(*) FILTER(WHERE stage IN ('new','contacted','qualified','demo') AND captured=4)::bigint AS complete,
 count(*) FILTER(WHERE stage IN ('new','contacted','qualified','demo') AND use_case='')::bigint AS missing_use_case,
 count(*) FILTER(WHERE stage IN ('new','contacted','qualified','demo') AND workload='')::bigint AS missing_workload,
 count(*) FILTER(WHERE stage IN ('new','contacted','qualified','demo') AND decision_maker='')::bigint AS missing_decision_maker,
 count(*) FILTER(WHERE stage IN ('new','contacted','qualified','demo') AND buying_timeline='unknown')::bigint AS missing_timeline,
 count(*) FILTER(WHERE stage='won' AND (close_reason IS NULL OR close_stage<>stage))::bigint AS unclassified_won,
 count(*) FILTER(WHERE stage='lost' AND (close_reason IS NULL OR close_stage<>stage))::bigint AS unclassified_lost FROM pipeline;

-- name: QualificationOutcomeCounts :many
WITH pipeline AS (
 SELECT l.*,a.email AS owner_email,COALESCE(q.use_case,'')::text AS use_case,COALESCE(q.workload,'')::text AS workload,
 COALESCE(q.decision_maker,'')::text AS decision_maker,COALESCE(q.buying_timeline,'unknown')::text AS buying_timeline,
 (CASE WHEN COALESCE(q.use_case,'')<>'' THEN 1 ELSE 0 END+CASE WHEN COALESCE(q.workload,'')<>'' THEN 1 ELSE 0 END+
 CASE WHEN COALESCE(q.decision_maker,'')<>'' THEN 1 ELSE 0 END+CASE WHEN COALESCE(q.buying_timeline,'unknown')<>'unknown' THEN 1 ELSE 0 END)::integer AS captured,
 o.reason AS close_reason,o.stage AS close_stage
 FROM sales_leads l JOIN accounts a ON a.id=l.owner_id LEFT JOIN sales_qualifications q ON q.lead_id=l.id
 LEFT JOIN LATERAL (SELECT stage,reason FROM sales_outcomes WHERE lead_id=l.id ORDER BY lead_version DESC LIMIT 1) o ON true
 WHERE (sqlc.arg(all_owners)::boolean OR l.owner_id=sqlc.arg(actor_id)::uuid)
 AND (sqlc.arg(owner_filter)::text='' OR l.owner_id::text=sqlc.arg(owner_filter)::text)
)
SELECT stage,close_reason::text AS reason,count(*)::bigint AS count FROM pipeline
WHERE stage IN ('won','lost') AND close_stage=stage AND close_reason IS NOT NULL
GROUP BY stage,close_reason ORDER BY stage,count(*) DESC,close_reason;

-- name: ListMessageTemplates :many
SELECT * FROM sales_message_templates
WHERE (status='active' OR sqlc.arg(manager)::boolean) AND id>sqlc.arg(after_id)::uuid
ORDER BY id LIMIT sqlc.arg(row_limit)::integer;
-- name: GetMessageTemplate :one
SELECT * FROM sales_message_templates WHERE id=$1 AND (status='active' OR sqlc.arg(manager)::boolean);
-- name: InsertMessageTemplate :one
INSERT INTO sales_message_templates(id,title,category,stage,status,subject,body,updated_by)
SELECT sqlc.arg(id),sqlc.arg(title),sqlc.arg(category),sqlc.arg(stage),sqlc.arg(status),sqlc.arg(subject),sqlc.arg(body),sqlc.arg(actor_id)::uuid
WHERE sqlc.arg(manager)::boolean RETURNING id;
-- name: UpdateMessageTemplate :one
UPDATE sales_message_templates SET title=sqlc.arg(title),category=sqlc.arg(category),stage=sqlc.arg(stage),status=sqlc.arg(status),subject=sqlc.arg(subject),body=sqlc.arg(body),updated_by=sqlc.arg(actor_id)::uuid,updated_at=now(),version=version+1
WHERE id=sqlc.arg(id) AND version=sqlc.arg(version)::bigint AND sqlc.arg(manager)::boolean RETURNING id;
-- name: TemplateLead :one
SELECT l.id,l.name,l.email,l.company,l.stage,l.version,a.email AS owner_email,
 COALESCE((SELECT r.share_code FROM referral_links r WHERE r.owner_id=l.owner_id AND r.kind='sales' AND r.active
 AND a.status='active' AND a.email_verified_at IS NOT NULL AND a.mfa_enrolled_at IS NOT NULL),'')::text AS referral_code
FROM sales_leads l JOIN accounts a ON a.id=l.owner_id
WHERE l.id=sqlc.arg(lead_id)::uuid AND (l.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean);

-- name: OrgCheckoutReferralState :one
SELECT o.plan,o.status,COALESCE(o.stripe_subscription_item,'')::text AS subscription,
 (o.personal_org OR o.deleted_pending)::boolean AS excluded,
 (r.account_id IS NOT NULL)::boolean AS attributed,COALESCE(l.share_code,'')::text AS code,
 COALESCE(l.kind,'')::text AS kind,
 EXISTS (SELECT 1 FROM invoices i WHERE i.account_id=o.id AND NOT i.details ? 'ai_credit_pack'
  AND (i.amount_paid_cents>0 OR i.amount_refunded_cents>0 OR i.amount_refund_pending_cents>0))::boolean AS paid
FROM orgs o LEFT JOIN referral_attributions r ON r.account_id=o.id
 LEFT JOIN referral_links l ON l.code=r.code
WHERE o.id=sqlc.arg(org_id)::uuid;

-- name: SalesTeamRoster :many
SELECT lower(a.email)::text AS email,m.role FROM sales_team_members m
JOIN accounts a ON a.id=m.account_id WHERE m.active ORDER BY 1;

-- name: ListSalesTeamMembers :many
SELECT a.id,a.email,a.status,(a.email_verified_at IS NOT NULL)::boolean AS verified,
 (a.mfa_enrolled_at IS NOT NULL)::boolean AS mfa_enrolled,
 COALESCE(m.role,'')::text AS stored_role,COALESCE(m.active,false)::boolean AS stored_active,
 COALESCE(m.version,0)::bigint AS version,
 COALESCE(g.commission_bps,-1)::integer AS agreement_bps,g.effective_from AS agreement_from
FROM accounts a
LEFT JOIN sales_team_members m ON m.account_id=a.id
LEFT JOIN LATERAL (SELECT ag.commission_bps,ag.effective_from FROM sales_commission_agreements ag
 WHERE ag.account_id=a.id AND ag.effective_from<=now() ORDER BY ag.effective_from DESC,ag.created_at DESC LIMIT 1) g ON true
WHERE m.account_id IS NOT NULL OR lower(a.email)=ANY(sqlc.arg(config_emails)::text[])
ORDER BY lower(a.email),a.id;

-- name: SalesAccountByEmail :one
SELECT id,email FROM accounts WHERE lower(email)=lower(sqlc.arg(email)::text) ORDER BY id LIMIT 1;

-- name: InsertSalesTeamMember :execrows
INSERT INTO sales_team_members(account_id,role,active,updated_by) VALUES ($1,$2,true,$3)
ON CONFLICT (account_id) DO NOTHING;

-- name: UpdateSalesTeamMember :execrows
UPDATE sales_team_members SET role=$1,active=$2,updated_by=$3,version=version+1,updated_at=now()
WHERE account_id=$4 AND version=sqlc.arg(expected_version)::bigint;

-- name: InsertCommissionAgreement :exec
INSERT INTO sales_commission_agreements(id,account_id,commission_bps,effective_from,note,created_by)
VALUES ($1,$2,$3,$4,$5,$6);

-- name: ListCommissionAgreements :many
SELECT g.id,g.commission_bps,g.effective_from,g.note,g.created_at,COALESCE(c.email,'')::text AS created_by_email
FROM sales_commission_agreements g LEFT JOIN accounts c ON c.id=g.created_by
WHERE g.account_id=$1 ORDER BY g.effective_from DESC,g.created_at DESC LIMIT 100;

-- name: CurrentCommissionBps :one
SELECT commission_bps FROM sales_commission_agreements
WHERE account_id=$1 AND effective_from<=now() ORDER BY effective_from DESC,created_at DESC LIMIT 1;

-- name: LockSalesCredit :one
SELECT r.account_id,r.commission_bps,l.kind,l.owner_id,
 EXISTS(SELECT 1 FROM sales_commission_payouts p WHERE p.account_id=r.account_id AND p.voided_at IS NULL)::boolean AS has_payout
FROM referral_attributions r JOIN referral_links l ON l.code=r.code
WHERE r.account_id=$1 FOR UPDATE OF r;

-- name: MoveSalesCredit :execrows
UPDATE referral_attributions SET code=$1,commission_bps=$2,updated_by=$3,updated_at=now() WHERE account_id=$4;

-- name: InsertCreditChange :exec
INSERT INTO referral_credit_changes(id,account_id,from_owner_id,to_owner_id,from_commission_bps,to_commission_bps,reason,changed_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8);

-- name: ListCreditChanges :many
SELECT c.id,c.from_owner_id,c.to_owner_id,c.from_commission_bps,c.to_commission_bps,c.reason,c.created_at,
 COALESCE(f.email,'')::text AS from_email,COALESCE(t.email,'')::text AS to_email,COALESCE(b.email,'')::text AS changed_by_email
FROM referral_credit_changes c
LEFT JOIN accounts f ON f.id=c.from_owner_id LEFT JOIN accounts t ON t.id=c.to_owner_id LEFT JOIN accounts b ON b.id=c.changed_by
WHERE c.account_id=$1 ORDER BY c.created_at DESC LIMIT 50;

-- name: PayoutCandidate :one
SELECT v.owner_id,v.kind,v.currency,v.reward_status,v.reward_cents FROM sales_referral_overview v WHERE v.account_id=$1;

-- name: InsertPayout :exec
INSERT INTO sales_commission_payouts(id,account_id,owner_id,amount_cents,currency,paid_on,reference,note,recorded_by)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9);

-- name: VoidPayout :execrows
UPDATE sales_commission_payouts SET voided_at=now(),voided_by=$1,void_reason=$2
WHERE id=$3 AND voided_at IS NULL;

-- name: ListPayouts :many
SELECT p.id,p.account_id,p.owner_id,p.amount_cents,p.currency,p.paid_on,p.reference,p.note,p.created_at,
 p.voided_at,p.void_reason,COALESCE(o.email,'')::text AS owner_email,COALESCE(v.email,'')::text AS customer_email,
 COALESCE(v.org_name,'')::text AS customer_org,COALESCE(rb.email,'')::text AS recorded_by_email
FROM sales_commission_payouts p
LEFT JOIN accounts o ON o.id=p.owner_id
LEFT JOIN sales_referral_overview v ON v.account_id=p.account_id
LEFT JOIN accounts rb ON rb.id=p.recorded_by
WHERE (p.owner_id=sqlc.arg(actor_id)::uuid OR sqlc.arg(all_owners)::boolean)
 AND (sqlc.arg(owner_filter)::text='' OR p.owner_id::text=sqlc.arg(owner_filter)::text)
 AND (sqlc.arg(include_voided)::boolean OR p.voided_at IS NULL)
ORDER BY p.paid_on DESC,p.created_at DESC,p.id LIMIT 200;
