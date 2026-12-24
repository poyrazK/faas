-- Projection of account/invoice fields read by the referral view.
CREATE TABLE accounts (id uuid PRIMARY KEY, email text NOT NULL, plan text NOT NULL, status text NOT NULL, email_verified_at timestamptz, mfa_enrolled_at timestamptz, stripe_subscription_item text);
CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL);
CREATE TABLE orgs (id uuid PRIMARY KEY, name text NOT NULL, plan text NOT NULL, status text NOT NULL, personal_org boolean NOT NULL, deleted_pending boolean NOT NULL, stripe_subscription_item text);
CREATE TABLE resource_namespaces (id uuid PRIMARY KEY);
CREATE TABLE invoices (id uuid PRIMARY KEY, account_id uuid NOT NULL, status text NOT NULL, currency text NOT NULL, amount_paid_cents bigint NOT NULL, subtotal_cents bigint NOT NULL, tax_cents bigint NOT NULL, amount_refunded_cents bigint NOT NULL, amount_refund_pending_cents bigint NOT NULL, details jsonb NOT NULL, created_at timestamptz NOT NULL);




CREATE TABLE referral_links (
 code text PRIMARY KEY CHECK (code ~ '^[A-Za-z0-9_-]{22}$'),
 owner_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 kind text NOT NULL CHECK (kind IN ('customer','sales')),
 active boolean NOT NULL DEFAULT true,
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 UNIQUE (owner_id,kind)
);

CREATE TABLE referral_attributions (
 account_id uuid PRIMARY KEY REFERENCES resource_namespaces(id) ON DELETE CASCADE,
 code text NOT NULL REFERENCES referral_links(code) ON DELETE CASCADE,
 currency text NOT NULL CHECK (currency IN ('usd','eur')),
 customer_reward_cents bigint NOT NULL CHECK (customer_reward_cents BETWEEN 0 AND 100000000),
 referred_reward_cents bigint NOT NULL CHECK (referred_reward_cents BETWEEN 0 AND 100000000),
 commission_bps integer NOT NULL CHECK (commission_bps BETWEEN 0 AND 10000),
 hold_days integer NOT NULL CHECK (hold_days BETWEEN 0 AND 365),
 conversion_days integer NOT NULL CHECK (conversion_days BETWEEN 1 AND 365),
 first_paid_invoice_id uuid CHECK (first_paid_invoice_id IS NULL OR first_paid_invoice_id<>'00000000-0000-0000-0000-000000000000'),
 first_paid_at timestamptz CHECK (first_paid_at IS NULL OR isfinite(first_paid_at)),
 CHECK ((first_paid_invoice_id IS NULL)=(first_paid_at IS NULL)),
 stage text NOT NULL DEFAULT 'new' CHECK (stage IN ('new','contacted','qualified','lost')),
 note text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 2000),
 follow_up date CHECK (follow_up IS NULL OR isfinite(follow_up)),
 updated_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at))
);
ALTER TABLE referral_attributions ADD COLUMN attribution_source text NOT NULL DEFAULT 'signup'
 CHECK (attribution_source IN ('signup','checkout'));
ALTER TABLE referral_attributions ADD COLUMN subject_kind text NOT NULL DEFAULT 'account' CHECK (subject_kind IN ('account','org'));
ALTER TABLE referral_attributions ADD COLUMN selected_by uuid;
CREATE INDEX referral_attributions_link ON referral_attributions(code,account_id);

-- The first observed paid invoice is retained by the invoice writer in the
-- same transaction. Refunds never advance attribution to a later invoice.
-- Moved below the payout table it reads.
ALTER TABLE referral_links ADD COLUMN share_code text CHECK (share_code IS NULL OR share_code ~ '^[A-Z0-9]{6}$');
CREATE UNIQUE INDEX referral_links_share_code_unique ON referral_links(share_code) WHERE share_code IS NOT NULL;


SET LOCAL lock_timeout = '5s';

CREATE TABLE sales_leads (
 id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
 owner_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 name text NOT NULL CHECK (name=btrim(name) AND octet_length(name) BETWEEN 1 AND 120),
 email text NOT NULL CHECK (email=lower(btrim(email)) AND octet_length(email) BETWEEN 3 AND 254),
 company text NOT NULL DEFAULT '' CHECK (octet_length(company)<=200),
 stage text NOT NULL DEFAULT 'new' CHECK (stage IN ('new','contacted','qualified','demo','won','lost')),
 note text NOT NULL DEFAULT '' CHECK (octet_length(note)<=2000),
 version bigint NOT NULL DEFAULT 1 CHECK (version>0),
 created_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 updated_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at)),
 UNIQUE(owner_id,email)
);
CREATE INDEX sales_leads_owner_page ON sales_leads(owner_id,id);

CREATE TABLE sales_tasks (
 id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
 lead_id uuid NOT NULL REFERENCES sales_leads(id) ON DELETE CASCADE,
 title text NOT NULL CHECK (title=btrim(title) AND octet_length(title) BETWEEN 1 AND 200),
 due_on date NOT NULL CHECK (isfinite(due_on) AND due_on BETWEEN DATE '2000-01-01' AND DATE '2100-12-31'),
 completed_at timestamptz CHECK (completed_at IS NULL OR isfinite(completed_at)),
 version bigint NOT NULL DEFAULT 1 CHECK (version>0),
 created_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 updated_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at))
);
CREATE INDEX sales_tasks_lead ON sales_tasks(lead_id);
CREATE INDEX sales_tasks_due_page ON sales_tasks(due_on,id);


SET LOCAL lock_timeout = '5s';

-- Serialize deduplication and round-robin assignment across apid processes.
CREATE TABLE sales_intake_routing (
 id smallint PRIMARY KEY CHECK (id=1),
 last_owner_id uuid REFERENCES accounts(id) ON DELETE SET NULL
);
INSERT INTO sales_intake_routing(id) VALUES(1);

CREATE TABLE sales_inquiries (
 id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
 name text NOT NULL CHECK (name=btrim(name) AND octet_length(name) BETWEEN 1 AND 120),
 email text NOT NULL CHECK (email=lower(btrim(email)) AND octet_length(email) BETWEEN 3 AND 254),
 company text NOT NULL DEFAULT '' CHECK (octet_length(company)<=200),
 intent text NOT NULL CHECK (intent IN ('contact','demo')),
 message text NOT NULL CHECK (octet_length(message) BETWEEN 1 AND 1500),
 latest_message text NOT NULL DEFAULT '' CHECK (octet_length(latest_message)<=1500),
 requested_code text NOT NULL DEFAULT '' CHECK (requested_code='' OR requested_code ~ '^[A-Z0-9]{6}$'),
 status text NOT NULL CHECK (status IN ('pending','assigned','closed')),
 reason text NOT NULL CHECK (reason IN ('','no_reps','code_unavailable','owner_conflict','multiple_leads','owner_unavailable','lead_unavailable')),
 lead_id uuid REFERENCES sales_leads(id) ON DELETE SET NULL,
 task_id uuid REFERENCES sales_tasks(id) ON DELETE SET NULL,
 repeat_count bigint NOT NULL DEFAULT 0 CHECK (repeat_count>=0),
 version bigint NOT NULL DEFAULT 1 CHECK (version>0),
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 last_received_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(last_received_at)),
 updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at))
);
CREATE UNIQUE INDEX sales_inquiries_active_email ON sales_inquiries(email) WHERE status<>'closed';
CREATE INDEX sales_inquiries_lead ON sales_inquiries(lead_id);
CREATE INDEX sales_inquiries_page ON sales_inquiries(status,id);

-- Opaque, expiring anti-replay receipts hold no contact or network information.
CREATE TABLE sales_intake_receipts (
 nonce uuid PRIMARY KEY CHECK (nonce <> '00000000-0000-0000-0000-000000000000'),
 expires_at timestamptz NOT NULL CHECK (isfinite(expires_at))
);
CREATE INDEX sales_intake_receipts_expiry ON sales_intake_receipts(expires_at);

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE sales_activities (
 id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
 lead_id uuid NOT NULL REFERENCES sales_leads(id) ON DELETE CASCADE,
 actor_id uuid REFERENCES accounts(id) ON DELETE SET NULL,
 kind text NOT NULL CHECK (kind IN ('call','email','demo','note')),
 summary text NOT NULL CHECK (summary=btrim(summary) AND octet_length(summary) BETWEEN 1 AND 1000),
 outcome text NOT NULL DEFAULT '' CHECK (octet_length(outcome)<=500),
 next_step text NOT NULL DEFAULT '' CHECK (octet_length(next_step)<=500),
 occurred_at timestamptz NOT NULL CHECK (isfinite(occurred_at) AND occurred_at>='2000-01-01T00:00:00Z'),
 recorded_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(recorded_at)),
 follow_up_title text NOT NULL DEFAULT '' CHECK (octet_length(follow_up_title)<=200),
 follow_up_on date CHECK (follow_up_on IS NULL OR (isfinite(follow_up_on) AND follow_up_on BETWEEN DATE '2000-01-01' AND DATE '2100-12-31')),
 task_id uuid REFERENCES sales_tasks(id) ON DELETE SET NULL,
 CHECK (occurred_at<=recorded_at),
 CHECK ((follow_up_title='')=(follow_up_on IS NULL))
);
CREATE INDEX sales_activities_page ON sales_activities(lead_id,occurred_at DESC,id DESC);
CREATE INDEX sales_activities_contact ON sales_activities(lead_id,occurred_at DESC) WHERE kind IN ('call','email','demo');

-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE sales_qualifications (
 lead_id uuid PRIMARY KEY REFERENCES sales_leads(id) ON DELETE CASCADE,
 use_case text NOT NULL DEFAULT '' CHECK (octet_length(use_case)<=1000),
 workload text NOT NULL DEFAULT '' CHECK (octet_length(workload)<=1000),
 decision_maker text NOT NULL DEFAULT '' CHECK (octet_length(decision_maker)<=200),
 buying_timeline text NOT NULL DEFAULT 'unknown' CHECK (buying_timeline IN ('unknown','exploring','30_days','90_days','later','date')),
 decision_on date CHECK (decision_on IS NULL OR (isfinite(decision_on) AND decision_on BETWEEN DATE '2000-01-01' AND DATE '2100-12-31')),
 priority text NOT NULL DEFAULT 'unknown' CHECK (priority IN ('unknown','low','medium','high')),
 product_fit text NOT NULL DEFAULT 'unknown' CHECK (product_fit IN ('unknown','strong','partial','poor')),
 blocker text NOT NULL DEFAULT '' CHECK (octet_length(blocker)<=1000),
 version bigint NOT NULL DEFAULT 1 CHECK (version>0),
 updated_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at)),
 CHECK ((buying_timeline='date')=(decision_on IS NOT NULL))
);
CREATE TABLE sales_outcomes (
 id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
 lead_id uuid NOT NULL REFERENCES sales_leads(id) ON DELETE CASCADE,
 lead_version bigint NOT NULL CHECK (lead_version>0),
 stage text NOT NULL CHECK (stage IN ('won','lost')),
 reason text NOT NULL CHECK (
  (stage='won' AND reason IN ('product_fit','capabilities','value','experience','referral','other')) OR
  (stage='lost' AND reason IN ('product_gap','budget','timing','competitor','no_response','no_need','other'))),
 note text NOT NULL DEFAULT '' CHECK (octet_length(note)<=1000),
 actor_id uuid REFERENCES accounts(id) ON DELETE SET NULL,
 owner_id uuid REFERENCES accounts(id) ON DELETE SET NULL,
 recorded_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(recorded_at)),
 CHECK (reason<>'other' OR btrim(note)<>''),
 UNIQUE(lead_id,lead_version)
);
CREATE INDEX sales_outcomes_latest ON sales_outcomes(lead_id,lead_version DESC);

CREATE TABLE sales_message_templates (
 id uuid PRIMARY KEY CHECK (id <> '00000000-0000-0000-0000-000000000000'),
 title text NOT NULL CHECK (octet_length(title) BETWEEN 1 AND 120 AND btrim(title)<>''),
 category text NOT NULL CHECK (category IN ('intro','demo','follow_up','stalled')),
 stage text NOT NULL DEFAULT '' CHECK (stage IN ('','new','contacted','qualified','demo','won','lost')),
 status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','active','archived')),
 subject text NOT NULL DEFAULT '' CHECK (octet_length(subject)<=200),
 body text NOT NULL CHECK (octet_length(body) BETWEEN 1 AND 4000 AND btrim(body)<>''),
 version bigint NOT NULL DEFAULT 1 CHECK (version>0),
 updated_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at))
);
CREATE INDEX sales_message_templates_page ON sales_message_templates(status,id);

-- Managers and salespeople managed by an owner admin in the sales portal.
-- Owner admins come only from FAAS_SALES_ADMIN_EMAILS. Removal deactivates.
CREATE TABLE sales_team_members (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 role text NOT NULL CHECK (role IN ('manager','rep')),
 active boolean NOT NULL DEFAULT true,
 updated_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 updated_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(updated_at))
);

-- Append-only agreement history. The agreement in force when a customer is
-- attributed is copied onto that attribution and never rewritten.
CREATE TABLE sales_commission_agreements (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 commission_bps integer NOT NULL CHECK (commission_bps BETWEEN 0 AND 10000),
 effective_from timestamptz NOT NULL CHECK (isfinite(effective_from)),
 note text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 500),
 created_by uuid REFERENCES accounts(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at))
);
CREATE INDEX sales_commission_agreements_current
 ON sales_commission_agreements(account_id,effective_from DESC,created_at DESC);

-- Audited moves of sales credit between salespeople.
CREATE TABLE referral_credit_changes (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL REFERENCES referral_attributions(account_id) ON DELETE CASCADE,
 from_owner_id uuid,
 to_owner_id uuid NOT NULL,
 from_commission_bps integer NOT NULL CHECK (from_commission_bps BETWEEN 0 AND 10000),
 to_commission_bps integer NOT NULL CHECK (to_commission_bps BETWEEN 0 AND 10000),
 reason text NOT NULL CHECK (octet_length(reason) BETWEEN 1 AND 500),
 changed_by uuid,
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at))
);
CREATE INDEX referral_credit_changes_account ON referral_credit_changes(account_id,created_at);

-- Bookkeeping of commission paid outside Gregale. No money moves here.
CREATE TABLE sales_commission_payouts (
 id uuid PRIMARY KEY,
 account_id uuid NOT NULL REFERENCES referral_attributions(account_id) ON DELETE CASCADE,
 owner_id uuid NOT NULL,
 amount_cents bigint NOT NULL CHECK (amount_cents BETWEEN 1 AND 100000000),
 currency text NOT NULL CHECK (currency IN ('usd','eur')),
 paid_on date NOT NULL CHECK (isfinite(paid_on)),
 reference text NOT NULL DEFAULT '' CHECK (octet_length(reference) <= 200),
 note text NOT NULL DEFAULT '' CHECK (octet_length(note) <= 500),
 recorded_by uuid,
 created_at timestamptz NOT NULL DEFAULT now() CHECK (isfinite(created_at)),
 voided_at timestamptz CHECK (voided_at IS NULL OR isfinite(voided_at)),
 voided_by uuid,
 void_reason text NOT NULL DEFAULT '' CHECK (octet_length(void_reason) <= 500),
 CHECK ((voided_at IS NULL) = (void_reason = ''))
);
CREATE UNIQUE INDEX sales_commission_payouts_live
 ON sales_commission_payouts(account_id) WHERE voided_at IS NULL;
CREATE INDEX sales_commission_payouts_owner ON sales_commission_payouts(owner_id,paid_on);

CREATE VIEW sales_referral_overview AS
SELECT r.account_id,l.owner_id,l.kind,
 COALESCE(a.email,buyer.email,'') AS email,
 COALESCE(a.plan,o.plan,'')::text AS plan,
 COALESCE(a.status,o.status,'')::text AS account_status,
 r.created_at,r.stage,r.note,r.follow_up,r.currency,
 (SELECT count(*) FROM apps ap WHERE ap.account_id=r.account_id) AS apps,
 COALESCE(i.status='paid',false)::boolean AS paid,
 COALESCE(i.amount_paid_cents,0)::bigint AS paid_cents,
 (r.first_paid_at + make_interval(days=>r.hold_days))::timestamptz AS eligible_at,
 CASE
  WHEN r.first_paid_at IS NULL THEN 'registered'
  WHEN i.id IS NULL THEN 'review'
  WHEN i.status<>'paid' OR i.amount_refunded_cents>0 OR i.amount_refund_pending_cents>0 THEN 'reversed'
  WHEN i.currency<>r.currency THEN 'currency_mismatch'
  WHEN owner.status<>'active'
    OR (r.subject_kind='account' AND (a.id IS NULL OR a.status<>'active' OR a.email_verified_at IS NULL))
    OR (r.subject_kind='org' AND (o.id IS NULL OR o.status<>'active' OR o.deleted_pending)) THEN 'review'
  WHEN (l.kind='customer' AND r.customer_reward_cents=0 AND r.referred_reward_cents=0)
    OR (l.kind='sales' AND r.commission_bps=0) THEN 'unconfigured'
  WHEN now()<r.first_paid_at+make_interval(days=>r.hold_days) THEN 'holding'
  ELSE 'eligible'
 END AS reward_status,
 CASE WHEN l.kind='customer' THEN r.customer_reward_cents
  ELSE COALESCE(trunc(LEAST(i.subtotal_cents,GREATEST(i.amount_paid_cents-i.tax_cents,0))::numeric*r.commission_bps/10000)::bigint,0)
 END::bigint AS reward_cents,
 CASE WHEN l.kind='customer' THEN r.referred_reward_cents ELSE 0::bigint END AS referred_reward_cents,
 r.subject_kind,
 COALESCE(o.name,'')::text AS org_name,
 r.commission_bps,
 p.id AS payout_id,
 COALESCE(p.amount_cents,0)::bigint AS payout_cents,
 p.paid_on AS payout_paid_on
FROM referral_attributions r
JOIN referral_links l ON l.code=r.code
LEFT JOIN accounts a ON a.id=r.account_id AND r.subject_kind='account'
LEFT JOIN orgs o ON o.id=r.account_id AND r.subject_kind='org'
LEFT JOIN accounts buyer ON buyer.id=r.selected_by
JOIN accounts owner ON owner.id=l.owner_id
LEFT JOIN invoices i ON i.id=r.first_paid_invoice_id AND i.account_id=r.account_id
LEFT JOIN sales_commission_payouts p ON p.account_id=r.account_id AND p.voided_at IS NULL;
