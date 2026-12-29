-- filename: 20261229130249300_alert_agent_loop_spend_metrics.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 5: agent_run_loops counts the hosted agent runs
-- that kept repeating the same tool calls, and agent_run_spend_usd is what the
-- runs active in the window spent on models. They follow the rules of the
-- other agent metrics (alert_rules_agent_metrics_chk): an app rule, in
-- production, with the webhook action and gt or gte.
--
-- Each CHECK is replaced online: a widened copy is added NOT VALID and
-- validated, the old one is replaced by the same text NOT VALID and validated,
-- and the copy is dropped. Every step commits on its own and is guarded, so a
-- rerun after a partial failure converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_new_chk') OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_chk' AND convalidated
     AND position('agent_run_loops' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
 ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_name_new_chk CHECK (agent_name IS NULL
     OR (metric IN ('agent_run_failures', 'agent_missed_runs', 'agent_run_loops', 'agent_run_spend_usd') AND agent_name ~ '^[a-z][a-z0-9-]{0,62}$')) NOT VALID;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_new_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_name_new_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE wide text;
BEGIN
 SELECT pg_get_constraintdef(oid) INTO wide FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_new_chk';
 IF wide IS NULL OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_chk'
     AND position('agent_run_loops' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_name_chk;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_name_chk %s NOT VALID', wide);
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_name_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_name_new_chk;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_metrics_new_chk') OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_metrics_chk' AND convalidated
     AND position('agent_run_loops' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
 ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_metrics_new_chk CHECK (metric NOT IN ('agent_run_failures', 'agent_missed_runs', 'agent_run_loops', 'agent_run_spend_usd')
     OR (action = 'webhook' AND app_id IS NOT NULL AND environment_id IS NULL AND comparison IN ('gt', 'gte'))) NOT VALID;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_metrics_new_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_metrics_new_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE wide text;
BEGIN
 SELECT pg_get_constraintdef(oid) INTO wide FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_metrics_new_chk';
 IF wide IS NULL OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_metrics_chk'
     AND position('agent_run_loops' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_metrics_chk;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_metrics_chk %s NOT VALID', wide);
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_metrics_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_metrics_new_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_new_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO STRICT base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position('agent_run_loops' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_new_chk CHECK ((%s) OR metric IN (%L, %L)) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'agent_run_loops', 'agent_run_spend_usd');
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
     AND position('agent_run_loops' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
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
DO $$ DECLARE rules_def text;
 clause constant text := ' OR (metric = ANY (ARRAY[''agent_run_loops''::text, ''agent_run_spend_usd''::text]))';
BEGIN
 IF EXISTS (SELECT 1 FROM alert_rules WHERE metric IN ('agent_run_loops', 'agent_run_spend_usd')) THEN
  RAISE EXCEPTION 'delete agent_run_loops and agent_run_spend_usd alert rules before rollback';
 END IF;
 SELECT pg_get_constraintdef(oid) INTO rules_def FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position(clause in rules_def) > 0 THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk;
  EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || replace(rules_def, clause, '');
 END IF;
END $$;
-- +goose StatementEnd
RESET lock_timeout;
