-- filename: 20261231194239300_alert_agent_score_metric.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 8: agent_run_score_avg is the average score, from
-- 0 to 1, of the hosted agent runs scored in the window. It fires when the
-- average is low, so it has its own CHECK beside alert_rules_agent_metrics_chk:
-- an app rule, in production, with the webhook action and lt or lte.
-- agent_score_name narrows it to one score.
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
     AND position('agent_run_score_avg' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
 ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_name_new_chk CHECK (agent_name IS NULL
     OR (metric IN ('agent_run_failures', 'agent_missed_runs', 'agent_run_loops', 'agent_run_spend_usd', 'agent_run_score_avg') AND agent_name ~ '^[a-z][a-z0-9-]{0,62}$')) NOT VALID;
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
     AND position('agent_run_score_avg' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_name_chk;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_name_chk %s NOT VALID', wide);
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_name_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_name_new_chk;
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS agent_score_name text;
COMMENT ON COLUMN alert_rules.agent_score_name IS
 'ADR-20261222121500 amendment 8: the score an agent_run_score_avg rule averages; null averages every score.';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_score_chk') THEN RETURN; END IF;
 ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_score_chk CHECK (CASE WHEN metric = 'agent_run_score_avg'
     THEN action = 'webhook' AND app_id IS NOT NULL AND environment_id IS NULL AND comparison IN ('lt', 'lte') AND threshold BETWEEN 0 AND 1
      AND (agent_score_name IS NULL OR agent_score_name ~ '^[a-z0-9][a-z0-9_-]{0,63}$')
     ELSE agent_score_name IS NULL END) NOT VALID;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_score_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_new_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO STRICT base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position('agent_run_score_avg' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_new_chk CHECK ((%s) OR metric = %L) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'agent_run_score_avg');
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
     AND position('agent_run_score_avg' in pg_get_constraintdef(oid)) > 0) THEN RETURN; END IF;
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
DO $$ DECLARE metrics_def text; names_def text;
 clause constant text := ' OR (metric = ''agent_run_score_avg''::text)';
BEGIN
 IF EXISTS (SELECT 1 FROM alert_rules WHERE metric = 'agent_run_score_avg') THEN
  RAISE EXCEPTION 'delete agent_run_score_avg alert rules before rollback';
 END IF;
 SELECT pg_get_constraintdef(oid) INTO metrics_def FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position(clause in metrics_def) > 0 THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk;
  EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || replace(metrics_def, clause, '');
 END IF;
 SELECT pg_get_constraintdef(oid) INTO names_def FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_chk';
 IF position(', ''agent_run_score_avg''::text' in names_def) > 0 THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_agent_name_chk;
  EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_name_chk ' || replace(names_def, ', ''agent_run_score_avg''::text', '');
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_score_chk;
ALTER TABLE alert_rules DROP COLUMN IF EXISTS agent_score_name;
RESET lock_timeout;
