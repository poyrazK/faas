-- filename: 20261129084306100_alert_cron_missed_runs.sql
-- migration-compat: expand
-- ADR-045 amendment 2: cron_missed_runs counts a cron's scheduled times since
-- its last successful run. Production app rules only, webhook action, gt/gte
-- (alert_rules_cron_missed_runs_chk); cron_id may narrow it to one cron. The
-- metric CHECKs and alert_rules_cron_id_chk are replaced online: a widened
-- copy is added NOT VALID and validated before the old one is dropped. Every
-- step commits on its own and is guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_cron_missed_runs_chk') THEN
  ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_cron_missed_runs_chk CHECK (metric <> 'cron_missed_runs'
    OR (action = 'webhook' AND app_id IS NOT NULL AND environment_id IS NULL AND comparison IN ('gt', 'gte'))) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_cron_missed_runs_chk;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_cron_id_v2_chk')
    AND NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_cron_id_chk'
                    AND position('cron_missed_runs' in pg_get_constraintdef(oid)) > 0) THEN
  ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_cron_id_v2_chk CHECK (cron_id IS NULL
    OR (metric = 'failed_invocations' AND failure_source = 'cron' AND app_id IS NOT NULL)
    OR (metric = 'cron_missed_runs' AND app_id IS NOT NULL)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_cron_id_v2_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_cron_id_v2_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_cron_id_v2_chk') THEN
  ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_cron_id_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_cron_id_chk') THEN
  ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_cron_id_chk CHECK (cron_id IS NULL
    OR (metric = 'failed_invocations' AND failure_source = 'cron' AND app_id IS NOT NULL)
    OR (metric = 'cron_missed_runs' AND app_id IS NOT NULL)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_cron_id_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_cron_id_v2_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_cron_missed_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO base FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF base IS NULL OR position('cron_missed_runs' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_cron_missed_chk CHECK ((%s) OR metric = %L) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'cron_missed_runs');
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_cron_missed_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_cron_missed_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_cron_missed_chk') THEN
  ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE widened text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO widened FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_cron_missed_chk';
 EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || widened || ' NOT VALID';
END $$;
-- +goose StatementEnd
ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_metric_chk;
ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_metric_cron_missed_chk;
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_cron_missed_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO base FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk';
 IF base IS NULL OR position('cron_missed_runs' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_cron_missed_chk CHECK ((%s) OR metric = %L) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'cron_missed_runs');
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_cron_missed_chk') THEN
  ALTER TABLE alert_presets VALIDATE CONSTRAINT alert_presets_metric_cron_missed_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_cron_missed_chk') THEN
  ALTER TABLE alert_presets DROP CONSTRAINT IF EXISTS alert_presets_metric_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE widened text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO widened FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_cron_missed_chk';
 EXECUTE 'ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_chk ' || widened || ' NOT VALID';
END $$;
-- +goose StatementEnd
ALTER TABLE alert_presets VALIDATE CONSTRAINT alert_presets_metric_chk;
ALTER TABLE alert_presets DROP CONSTRAINT IF EXISTS alert_presets_metric_cron_missed_chk;
INSERT INTO alert_presets(name, display_name, description, category, metric, comparison, threshold, window_spec, default_cooldown_minutes, minimum_plan)
SELECT 'cron_missed', 'Cron stopped succeeding',
       'A cron of this app has not succeeded for 3 or more of its scheduled times.',
       'reliability', 'cron_missed_runs', 'gte', 3, '1h', 60, 'hobby'
WHERE NOT EXISTS (SELECT 1 FROM alert_presets WHERE name = 'cron_missed');
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ DECLARE rules_def text; presets_def text;
 clause constant text := ' OR (metric = ''cron_missed_runs''::text)';
BEGIN
 IF EXISTS (SELECT 1 FROM alert_rules WHERE metric = 'cron_missed_runs') THEN
  RAISE EXCEPTION 'delete cron_missed_runs alert rules before rollback';
 END IF;
 DELETE FROM alert_presets WHERE name = 'cron_missed';
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_cron_missed_runs_chk;
 ALTER TABLE alert_rules DROP CONSTRAINT IF EXISTS alert_rules_cron_id_chk;
 ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_cron_id_chk CHECK (cron_id IS NULL
   OR (metric = 'failed_invocations' AND failure_source = 'cron' AND app_id IS NOT NULL));
 SELECT pg_get_constraintdef(oid) INTO rules_def FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 IF position(clause in rules_def) > 0 THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk;
  EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' || replace(rules_def, clause, '');
 END IF;
 SELECT pg_get_constraintdef(oid) INTO presets_def FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk';
 IF position(clause in presets_def) > 0 THEN
  ALTER TABLE alert_presets DROP CONSTRAINT alert_presets_metric_chk;
  EXECUTE 'ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_chk ' || replace(presets_def, clause, '');
 END IF;
END $$;
-- +goose StatementEnd
RESET lock_timeout;
