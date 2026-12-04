-- filename: 20261204171435300_alert_rules_cache_refresh_wakes.sql
-- migration-compat: contract
-- Validate widened checks before swapping them in, so writes stay available
-- during validation and the old metric vocabulary is admitted throughout.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
DECLARE metric_def text; edge_def text;
BEGIN
 SELECT pg_get_constraintdef(oid) INTO metric_def FROM pg_constraint
  WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 SELECT pg_get_constraintdef(oid) INTO edge_def FROM pg_constraint
  WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_edge_rule_chk';
 IF metric_def IS NULL OR edge_def IS NULL THEN
  RAISE EXCEPTION 'missing alert_rules metric constraints';
 END IF;
 IF position('''cache_refresh_wakes''' IN metric_def) > 0 THEN RETURN; END IF;
 IF position('''edge_rule_activity''::text]' IN edge_def) = 0 THEN
  RAISE EXCEPTION 'unrecognized alert_rules_edge_rule_chk: %', edge_def;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass
                 AND conname = 'alert_rules_cache_metric_next_chk') THEN
  EXECUTE format('ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_cache_metric_next_chk CHECK ((%s) OR metric = %L) NOT VALID',
                 regexp_replace(metric_def, '^CHECK \((.*)\)$', '\1'), 'cache_refresh_wakes');
  EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_cache_edge_next_chk ' ||
          replace(edge_def, '''edge_rule_activity''::text]', '''edge_rule_activity''::text, ''cache_refresh_wakes''::text]') ||
          ' NOT VALID';
  ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_cache_refresh_wakes_chk CHECK (
   metric <> 'cache_refresh_wakes' OR (
    edge_rule_id IS NOT NULL AND comparison IN ('gt', 'gte')
    AND threshold >= 1 AND threshold < 'Infinity'::double precision AND floor(threshold) = threshold
   )
  ) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass
             AND conname = 'alert_rules_cache_metric_next_chk') THEN
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_cache_metric_next_chk;
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_cache_edge_next_chk;
  ALTER TABLE alert_rules VALIDATE CONSTRAINT alert_rules_cache_refresh_wakes_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_rules'::regclass
             AND conname = 'alert_rules_cache_metric_next_chk') THEN
  ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk, DROP CONSTRAINT alert_rules_edge_rule_chk;
  ALTER TABLE alert_rules RENAME CONSTRAINT alert_rules_cache_metric_next_chk TO alert_rules_metric_chk;
  ALTER TABLE alert_rules RENAME CONSTRAINT alert_rules_cache_edge_next_chk TO alert_rules_edge_rule_chk;
 END IF;
END $$;
-- +goose StatementEnd
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
DECLARE metric_def text; edge_def text;
BEGIN
 LOCK TABLE alert_rules IN ACCESS EXCLUSIVE MODE;
 IF EXISTS (SELECT 1 FROM alert_rules WHERE metric = 'cache_refresh_wakes') THEN
  RAISE EXCEPTION 'cannot roll back while cache refresh wake alert rules exist';
 END IF;
 SELECT pg_get_constraintdef(oid) INTO metric_def FROM pg_constraint
  WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_metric_chk';
 SELECT pg_get_constraintdef(oid) INTO edge_def FROM pg_constraint
  WHERE conrelid = 'alert_rules'::regclass AND conname = 'alert_rules_edge_rule_chk';
 IF position(' OR (metric = ''cache_refresh_wakes''::text)' IN metric_def) = 0 THEN RETURN; END IF;
 ALTER TABLE alert_rules DROP CONSTRAINT alert_rules_metric_chk, DROP CONSTRAINT alert_rules_edge_rule_chk,
                         DROP CONSTRAINT alert_rules_cache_refresh_wakes_chk;
 EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_metric_chk ' ||
         replace(metric_def, ' OR (metric = ''cache_refresh_wakes''::text)', '');
 EXECUTE 'ALTER TABLE alert_rules ADD CONSTRAINT alert_rules_edge_rule_chk ' ||
         replace(edge_def, ', ''cache_refresh_wakes''::text]', ']');
END $$;
-- +goose StatementEnd
RESET lock_timeout;
