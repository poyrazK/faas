-- filename: 20261210015500100_mcp_error_spike_preset.sql
-- migration-compat: expand
-- ADR-20261209184217 §4: the mcp_error_spike preset over the existing MCP
-- protocol error-rate metric (alert_rules already accepts it, see
-- 20261017181314876_mcp_protocol_alerts). Only the preset catalog's metric
-- check widens, online as in 20261130200900200; every step commits on its
-- own and is guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ DECLARE base text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_mcp_protocol_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO base FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk';
 IF base IS NULL OR position('mcp_protocol_error_rate_pct' in base) > 0 THEN RETURN; END IF;
 EXECUTE format('ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_mcp_protocol_chk CHECK ((%s) OR metric = %L) NOT VALID',
   regexp_replace(base, '^CHECK \((.*)\)$', '\1'), 'mcp_protocol_error_rate_pct');
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_mcp_protocol_chk') THEN
  ALTER TABLE alert_presets VALIDATE CONSTRAINT alert_presets_metric_mcp_protocol_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_mcp_protocol_chk') THEN
  ALTER TABLE alert_presets DROP CONSTRAINT IF EXISTS alert_presets_metric_chk;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE widened text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO widened FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_mcp_protocol_chk';
 EXECUTE 'ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_chk ' || widened || ' NOT VALID';
END $$;
-- +goose StatementEnd
ALTER TABLE alert_presets VALIDATE CONSTRAINT alert_presets_metric_chk;
ALTER TABLE alert_presets DROP CONSTRAINT IF EXISTS alert_presets_metric_mcp_protocol_chk;
INSERT INTO alert_presets(name, display_name, description, category, metric, comparison, threshold, window_spec, default_cooldown_minutes, minimum_plan)
SELECT 'mcp_error_spike', 'MCP server error spike',
       'More than 5% of the MCP server''s calls failed over the last 15 minutes (JSON-RPC, tool, authorization, internal and timeout errors), sustained for 10 minutes with at least 20 calls.',
       'reliability', 'mcp_protocol_error_rate_pct', 'gt', 5, '15m', 60, 'hobby'
WHERE NOT EXISTS (SELECT 1 FROM alert_presets WHERE name = 'mcp_error_spike');
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ DECLARE presets_def text;
 clause constant text := ' OR (metric = ''mcp_protocol_error_rate_pct''::text)';
BEGIN
 DELETE FROM alert_presets WHERE name = 'mcp_error_spike';
 SELECT pg_get_constraintdef(oid) INTO presets_def FROM pg_constraint WHERE conrelid = 'alert_presets'::regclass AND conname = 'alert_presets_metric_chk';
 IF position(clause in presets_def) > 0 THEN
  ALTER TABLE alert_presets DROP CONSTRAINT alert_presets_metric_chk;
  EXECUTE 'ALTER TABLE alert_presets ADD CONSTRAINT alert_presets_metric_chk ' || replace(presets_def, clause, '');
 END IF;
END $$;
-- +goose StatementEnd
RESET lock_timeout;
