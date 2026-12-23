-- filename: 20261217091500400_negative_margin_alert_metric.sql
-- migration-compat: expand
-- ADR-20261209093623 amendment 1: negative_margin_customers counts the
-- account's customers whose month-to-date USD margin is below zero, from
-- apid's hourly customer_margin_checks. Customers belong to the account, so
-- a rule on any app counts them all (like job_failures), and the "Customer
-- margin negative" preset fires on gt 0.
--
-- alert_rules_negative_margin_customers_chk is added NOT VALID and
-- validated first. The metric CHECKs of alert_rules and alert_presets are
-- then replaced online, as in 20261112122644583_ai_budget_alert_metric: a
-- widened copy is added NOT VALID and validated, the old one dropped, the
-- old name re-added from the copy NOT VALID and validated, and the copy
-- dropped. Every step commits on its own and is guarded, so writers never
-- wait on a scan and a rerun after a partial failure converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_negative_margin_customers_chk') THEN
  ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_negative_margin_customers_chk CHECK ((metric <> 'negative_margin_customers')
    OR ((event_subscription_id IS NULL) AND (edge_rule_id IS NULL) AND (action = 'webhook')
      AND (comparison IN ('gt', 'gte')) AND (threshold >= 0) AND (threshold < 'Infinity'::double precision)
      AND (floor(threshold) = threshold) AND (window_spec IN ('1h', '6h', '24h')))) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_negative_margin_customers_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_negative_margin_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF base IS NULL OR position('negative_margin_customers' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_negative_margin_chk CHECK ((%s) OR metric = %L) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'negative_margin_customers');
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_negative_margin_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_negative_margin_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_negative_margin_chk') THEN
  ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE widened text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO widened FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_negative_margin_chk';
 EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || widened || ' NOT VALID';
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_negative_margin_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_negative_margin_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO base FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk';
 IF base IS NULL OR position('negative_margin_customers' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_negative_margin_chk CHECK ((%s) OR metric = %L) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'negative_margin_customers');
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_negative_margin_chk') THEN
  ALTER TABLE alert_presets VALIDATE CONSTRAINT alert_presets_metric_negative_margin_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_negative_margin_chk') THEN
  ALTER TABLE alert_presets DROP CONSTRAINT IF EXISTS alert_presets_metric_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE widened text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO widened FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_negative_margin_chk';
 EXECUTE 'ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_chk ' || widened || ' NOT VALID';
END $$;
-- +goose StatementEnd
ALTER TABLE alert_presets VALIDATE CONSTRAINT alert_presets_metric_chk;
ALTER TABLE alert_presets DROP CONSTRAINT IF EXISTS alert_presets_metric_negative_margin_chk;
INSERT INTO alert_presets(name, display_name, description, category, metric, comparison, threshold, window_spec, default_cooldown_minutes, minimum_plan)
SELECT 'customer_margin_negative', 'Customer margin negative',
       'A customer billed in USD costs more this month than its statement bills it: its share of app compute and the plan fee, plus its AI gateway spend. Checked hourly.',
       'cost', 'negative_margin_customers', 'gt', 0, '1h', 1440, 'hobby'
WHERE NOT EXISTS (SELECT 1 FROM alert_presets WHERE name = 'customer_margin_negative');
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ DECLARE rules_def text; presets_def text;
 clause constant text := ' OR (metric = ''negative_margin_customers''::text)';
BEGIN
 LOCK TABLE alert_rules IN ACCESS EXCLUSIVE MODE;
 IF EXISTS (SELECT 1 FROM alert_rules WHERE metric = 'negative_margin_customers') THEN
  RAISE EXCEPTION 'cannot roll back while negative_margin_customers alert rules exist';
 END IF;
 DELETE FROM alert_presets WHERE name = 'customer_margin_negative';
 SELECT pg_get_constraintdef(oid) INTO rules_def FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position(clause in rules_def) > 0 THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk;
  EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || replace(rules_def, clause, '');
 END IF;
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_negative_margin_customers_chk;
 SELECT pg_get_constraintdef(oid) INTO presets_def FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk';
 IF position(clause in presets_def) > 0 THEN
  ALTER TABLE alert_presets DROP CONSTRAINT alert_presets_metric_chk;
  EXECUTE 'ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_chk ' || replace(presets_def, clause, '');
 END IF;
END $$;
-- +goose StatementEnd
RESET lock_timeout;
