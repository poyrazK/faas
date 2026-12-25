-- filename: 20261225151911100_alert_agent_run_metrics.sql
-- migration-compat: expand
-- ADR-20261225110748 step 1: agent_run_failures counts hosted agent runs that
-- failed, timed out or ran out of memory; agent_missed_runs counts an agent's
-- scheduled times since its last successful run. Both watch production, on an
-- app rule, with the webhook action and gt or gte
-- (alert_rules_agent_metrics_chk). agent_name narrows either to one agent.
--
-- The metric CHECK is replaced online, as in
-- 20261217091500400_negative_margin_alert_metric: a widened copy is added NOT
-- VALID and validated, the old one dropped, the old name re-added from the
-- copy NOT VALID and validated, and the copy dropped. Every step commits on
-- its own and is guarded, so a rerun after a partial failure converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS agent_name text;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_chk') THEN
  ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_name_chk CHECK (agent_name IS NULL
    OR (metric IN ('agent_run_failures', 'agent_missed_runs') AND agent_name ~ '^[a-z][a-z0-9-]{0,62}$')) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_metrics_chk') THEN
  ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_metrics_chk CHECK (metric NOT IN ('agent_run_failures', 'agent_missed_runs')
    OR (action = 'webhook' AND app_id IS NOT NULL AND environment_id IS NULL AND comparison IN ('gt', 'gte'))) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_name_chk;
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_metrics_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_agent_runs_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF base IS NULL OR position('agent_missed_runs' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_agent_runs_chk CHECK ((%s) OR metric IN (%L, %L)) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'agent_run_failures', 'agent_missed_runs');
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_agent_runs_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_agent_runs_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_agent_runs_chk') THEN
  ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE widened text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO widened FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_agent_runs_chk';
 EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || widened || ' NOT VALID';
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_agent_runs_chk;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ DECLARE rules_def text;
 clause constant text := ' OR (metric = ANY (ARRAY[''agent_run_failures''::text, ''agent_missed_runs''::text]))';
BEGIN
 IF EXISTS (SELECT 1 FROM alert_rules WHERE metric IN ('agent_run_failures', 'agent_missed_runs')) THEN
  RAISE EXCEPTION 'delete agent_run_failures and agent_missed_runs alert rules before rollback';
 END IF;
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_metrics_chk;
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_name_chk;
 SELECT pg_get_constraintdef(oid) INTO rules_def FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position(clause in rules_def) > 0 THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk;
  EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || replace(rules_def, clause, '');
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules DROP COLUMN IF EXISTS agent_name;
RESET lock_timeout;
