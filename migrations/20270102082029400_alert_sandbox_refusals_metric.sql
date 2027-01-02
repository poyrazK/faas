-- filename: 20270102082029400_alert_sandbox_refusals_metric.sql
-- migration-compat: expand
-- ADR-20270101090000 §5: sandbox_refused_connections counts the connections
-- the account's sandbox sessions were not allowed to make. Sessions belong to
-- the account, so a rule on any app counts them all (like job_failures).
--
-- Each CHECK is added NOT VALID and validated on its own, and the metric CHECK
-- is replaced online through a widened copy. Every step is guarded, so a rerun
-- after a partial failure converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_sandbox_refusals_chk') THEN RETURN; END IF;
 ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_sandbox_refusals_chk CHECK (metric <> 'sandbox_refused_connections'
     OR (action = 'webhook' AND comparison IN ('gt', 'gte') AND threshold >= 0 AND window_spec IN ('5m', '15m', '1h', '6h', '24h'))) NOT VALID;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_sandbox_refusals_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_new_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO STRICT base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position('sandbox_refused_connections' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_new_chk CHECK ((%s) OR metric = %L) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'sandbox_refused_connections');
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_new_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_new_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE wide text;
BEGIN
 SELECT pg_get_constraintdef(oid) INTO wide FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_new_chk';
 IF wide IS NULL OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk'
     AND position('sandbox_refused_connections' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_chk;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk %s NOT VALID', wide);
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_new_chk;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ DECLARE metrics_def text;
 clause constant text := ' OR (metric = ''sandbox_refused_connections''::text)';
BEGIN
 IF EXISTS (SELECT 1 FROM alert_rules WHERE metric = 'sandbox_refused_connections') THEN
  RAISE EXCEPTION 'delete sandbox_refused_connections alert rules before rollback';
 END IF;
 SELECT pg_get_constraintdef(oid) INTO metrics_def FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position(clause in metrics_def) > 0 THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk;
  EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || replace(metrics_def, clause, '');
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_sandbox_refusals_chk;
RESET lock_timeout;
