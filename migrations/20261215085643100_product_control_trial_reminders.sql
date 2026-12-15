-- filename: 20261215085643100_product_control_trial_reminders.sql
-- migration-compat: expand
--
-- ADR-20261022180921 slice 2 (amendment 1): trial reminders in the customer
-- inbox and a "billing notices" email category.
--
--   * product_control_customers.trial_outcome records how a trial that
--     required a payment method resolved ('converted' or 'fell_back'), so the
--     inbox can say so after the plan has changed. '' = not resolved, or
--     resolved without a requirement (no reminder).
--   * product_control_email_subscriptions gains billing_notices/billing_since
--     and product_control_email_recoveries gains billing_notices. The consent
--     CHECKs widen to count the new category; each is replaced online: the
--     wider one is added NOT VALID under a _v2 name and validated (SHARE UPDATE
--     EXCLUSIVE, writes continue), then the old one is dropped.
--   * product_control_notification_reads accepts source_kind 'trial'.
--   * a partial index for the scan predicate that includes billing_notices.
--
-- Every step is its own transaction and re-runnable
-- (TestNewMigrationsAreReplaySafe).
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE product_control_customers ADD COLUMN IF NOT EXISTS trial_outcome text NOT NULL DEFAULT '';
-- +goose StatementBegin
DO $trial$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_customers'::regclass AND conname = 'product_control_customers_trial_outcome_chk') THEN
    ALTER TABLE product_control_customers ADD CONSTRAINT product_control_customers_trial_outcome_chk
      CHECK (trial_outcome IN ('', 'converted', 'fell_back') AND (trial_outcome = '' OR trial_resolved_at IS NOT NULL)) NOT VALID;
  END IF;
END
$trial$;
-- +goose StatementEnd
ALTER TABLE product_control_customers VALIDATE CONSTRAINT product_control_customers_trial_outcome_chk;

-- Workspace read state can now be kept for trial updates too.
-- +goose StatementBegin
DO $reads$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_notification_reads'::regclass AND conname = 'product_control_notification_reads_source_kind_v2') THEN
    ALTER TABLE product_control_notification_reads ADD CONSTRAINT product_control_notification_reads_source_kind_v2
      CHECK (source_kind IN ('help', 'work', 'trial')) NOT VALID;
  END IF;
END
$reads$;
-- +goose StatementEnd
ALTER TABLE product_control_notification_reads VALIDATE CONSTRAINT product_control_notification_reads_source_kind_v2;
ALTER TABLE product_control_notification_reads DROP CONSTRAINT IF EXISTS product_control_notification_reads_source_kind_check;

ALTER TABLE product_control_email_subscriptions ADD COLUMN IF NOT EXISTS billing_notices boolean NOT NULL DEFAULT false;
ALTER TABLE product_control_email_subscriptions ADD COLUMN IF NOT EXISTS billing_since timestamptz;
-- +goose StatementBegin
DO $subs$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_subscriptions'::regclass AND conname = 'product_control_email_subscriptions_consent_v2') THEN
    ALTER TABLE product_control_email_subscriptions ADD CONSTRAINT product_control_email_subscriptions_consent_v2
      CHECK ((work_outcomes OR help_replies OR billing_notices) = (expires_at IS NOT NULL)) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_subscriptions'::regclass AND conname = 'product_control_email_subscriptions_billing_since_chk') THEN
    ALTER TABLE product_control_email_subscriptions ADD CONSTRAINT product_control_email_subscriptions_billing_since_chk
      CHECK ((billing_since IS NULL OR isfinite(billing_since)) AND (NOT billing_notices OR billing_since IS NOT NULL)) NOT VALID;
  END IF;
END
$subs$;
-- +goose StatementEnd
ALTER TABLE product_control_email_subscriptions VALIDATE CONSTRAINT product_control_email_subscriptions_consent_v2;
ALTER TABLE product_control_email_subscriptions VALIDATE CONSTRAINT product_control_email_subscriptions_billing_since_chk;
ALTER TABLE product_control_email_subscriptions DROP CONSTRAINT IF EXISTS product_control_email_subscriptions_check;

ALTER TABLE product_control_email_recoveries ADD COLUMN IF NOT EXISTS billing_notices boolean NOT NULL DEFAULT false;
-- +goose StatementBegin
DO $recovery$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'product_control_email_recoveries'::regclass AND conname = 'product_email_recovery_consent_v2') THEN
    ALTER TABLE product_control_email_recoveries ADD CONSTRAINT product_email_recovery_consent_v2
      CHECK (work_outcomes OR help_replies OR billing_notices) NOT VALID;
  END IF;
END
$recovery$;
-- +goose StatementEnd
ALTER TABLE product_control_email_recoveries VALIDATE CONSTRAINT product_email_recovery_consent_v2;
ALTER TABLE product_control_email_recoveries DROP CONSTRAINT IF EXISTS product_email_recovery_consent;

-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'product_control_email_subscribers_v2' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX product_control_email_subscribers_v2';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS product_control_email_subscribers_v2
  ON product_control_email_subscriptions (id) WHERE work_outcomes OR help_replies OR billing_notices;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS product_control_email_subscribers_v2;
-- +goose StatementBegin
-- Billing-only consent cannot be expressed by the older schema: those choices
-- and recoveries are cleared before the narrower checks return.
DO $down$
BEGIN
  DELETE FROM product_control_email_recoveries WHERE NOT (work_outcomes OR help_replies);
  UPDATE product_control_email_subscriptions SET expires_at = NULL, grant_sealed = ''::bytea
   WHERE billing_notices AND NOT (work_outcomes OR help_replies);
  ALTER TABLE product_control_email_recoveries DROP CONSTRAINT IF EXISTS product_email_recovery_consent_v2;
  ALTER TABLE product_control_email_recoveries ADD CONSTRAINT product_email_recovery_consent CHECK (work_outcomes OR help_replies);
  ALTER TABLE product_control_email_recoveries DROP COLUMN IF EXISTS billing_notices;
  ALTER TABLE product_control_email_subscriptions DROP CONSTRAINT IF EXISTS product_control_email_subscriptions_consent_v2;
  ALTER TABLE product_control_email_subscriptions DROP CONSTRAINT IF EXISTS product_control_email_subscriptions_billing_since_chk;
  ALTER TABLE product_control_email_subscriptions ADD CONSTRAINT product_control_email_subscriptions_check
    CHECK ((work_outcomes OR help_replies) = (expires_at IS NOT NULL));
  ALTER TABLE product_control_email_subscriptions DROP COLUMN IF EXISTS billing_since;
  ALTER TABLE product_control_email_subscriptions DROP COLUMN IF EXISTS billing_notices;
  DELETE FROM product_control_notification_reads WHERE source_kind = 'trial';
  ALTER TABLE product_control_notification_reads DROP CONSTRAINT IF EXISTS product_control_notification_reads_source_kind_v2;
  ALTER TABLE product_control_notification_reads ADD CONSTRAINT product_control_notification_reads_source_kind_check
    CHECK (source_kind IN ('help', 'work'));
  ALTER TABLE product_control_customers DROP CONSTRAINT IF EXISTS product_control_customers_trial_outcome_chk;
  ALTER TABLE product_control_customers DROP COLUMN IF EXISTS trial_outcome;
END
$down$;
-- +goose StatementEnd
