-- filename: 20270101095531580_alert_agent_trace_metrics.sql
-- migration-compat: expand
-- ADR-20261228150000 amendment 1: alerts about agents that run outside Gregale.
-- Their names are the customer's own, so agent_name takes any text for them.
--
-- Each CHECK is replaced online: a widened copy is added NOT VALID and
-- validated, the old one is dropped, the same text is added under its name NOT
-- VALID and validated, and the copy is dropped. Every step commits on its own and is guarded, so a
-- rerun after a partial failure converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_trace_chk') THEN RETURN; END IF;
 ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_trace_chk CHECK (metric NOT IN ('agent_trace_failures', 'agent_trace_loops', 'agent_trace_cost_usd', 'agent_trace_score_avg')
     OR (action = 'webhook' AND app_id IS NOT NULL AND environment_id IS NULL
         AND CASE WHEN metric = 'agent_trace_score_avg' THEN comparison IN ('lt', 'lte') AND threshold BETWEEN 0 AND 1 ELSE comparison IN ('gt', 'gte') END)) NOT VALID;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_trace_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_new_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO STRICT base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position('agent_trace_score_avg' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_new_chk CHECK ((%s) OR metric IN (''agent_trace_failures'', ''agent_trace_loops'', ''agent_trace_cost_usd'', ''agent_trace_score_avg'')) NOT VALID', regexp_replace(base, '^CHECK \((.*)\)$', '\1'));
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
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_new_chk' AND convalidated)
    AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk'
     AND position('agent_trace_score_avg' in pg_get_constraintdef(oid)) = 0) THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE wide text;
BEGIN
 SELECT pg_get_constraintdef(oid) INTO wide FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_new_chk';
 IF wide IS NULL OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk') THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk %s NOT VALID', wide);
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_new_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_new_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO STRICT base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_chk';
 IF position('agent_trace_score_avg' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_name_new_chk CHECK ((%s) OR (metric IN (''agent_trace_failures'', ''agent_trace_loops'', ''agent_trace_cost_usd'', ''agent_trace_score_avg'') AND octet_length(agent_name) BETWEEN 1 AND 256)) NOT VALID', regexp_replace(base, '^CHECK \((.*)\)$', '\1'));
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
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_new_chk' AND convalidated)
    AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_chk'
     AND position('agent_trace_score_avg' in pg_get_constraintdef(oid)) = 0) THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_agent_name_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE wide text;
BEGIN
 SELECT pg_get_constraintdef(oid) INTO wide FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_new_chk';
 IF wide IS NULL OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_name_chk') THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_name_chk %s NOT VALID', wide);
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_name_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_name_new_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_score_new_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO STRICT base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_score_chk';
 IF position('agent_trace_score_avg' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_score_new_chk CHECK ((%s) OR (metric = ''agent_trace_score_avg'' AND agent_score_name ~ ''^[a-z0-9][a-z0-9_-]{0,63}$'')) NOT VALID', regexp_replace(base, '^CHECK \((.*)\)$', '\1'));
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_score_new_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_score_new_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_score_new_chk' AND convalidated)
    AND EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_score_chk'
     AND position('agent_trace_score_avg' in pg_get_constraintdef(oid)) = 0) THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_agent_score_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE wide text;
BEGIN
 SELECT pg_get_constraintdef(oid) INTO wide FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_score_new_chk';
 IF wide IS NULL OR EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_agent_score_chk') THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_agent_score_chk %s NOT VALID', wide);
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_agent_score_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_score_new_chk;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ DECLARE name text; def text; narrow text;
BEGIN
 IF EXISTS (SELECT 1 FROM alert_rules WHERE metric LIKE 'agent\_trace\_%') THEN
  RAISE EXCEPTION 'delete the agent_trace_* alert rules before rollback';
 END IF;
 FOREACH name IN ARRAY ARRAY['alert_rules_metric_chk', 'alert_rules_agent_name_chk', 'alert_rules_agent_score_chk'] LOOP
  SELECT pg_get_constraintdef(oid) INTO def FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = name;
  -- The widened CHECK is ((old) OR new); new is the last OR that names a trace metric.
  narrow := regexp_replace(def, '^CHECK \(\((.*) OR \(+metric = (ANY \(ARRAY\[''agent_trace_failures''|''agent_trace_score_avg'').*$', 'CHECK (\1)');
  IF narrow <> def THEN
   EXECUTE format('ALTER TABLE alert_rules DROP CONSTRAINT %I', name);
   EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT %I %s', name, narrow);
  END IF;
 END LOOP;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_agent_trace_chk;
RESET lock_timeout;
