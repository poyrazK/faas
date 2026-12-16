-- filename: 20261216163744300_flag_experiment_ai_cost_metric.sql
-- migration-compat: expand
-- ADR-20261215190241 §4, slice 2: experiments gain the ai_cost metric kind.
-- The experiment CHECK is widened under a new name NOT VALID, validated,
-- and the old one dropped. Every step is re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $experiments$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'flag_experiments'::regclass AND conname = 'flag_experiments_v5_chk') THEN
    ALTER TABLE flag_experiments ADD CONSTRAINT flag_experiments_v5_chk CHECK (
        key ~ '^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$'
        AND metric_event ~ '^[a-z][a-z0-9_.-]{0,63}$'
        AND metric_kind IN ('conversion', 'mean', 'funnel', 'retention', 'ratio', 'percentile', 'ai_cost')
        AND status IN ('draft', 'running', 'stopped')
        AND mixing_lift > 0 AND mixing_lift <= 1
        AND jsonb_typeof(weights) = 'object' AND jsonb_typeof(min_p_values) = 'object'
        AND jsonb_typeof(min_cuped_p_values) = 'object' AND jsonb_typeof(metric_definition) = 'object'
        AND jsonb_typeof(guardrails) = 'object'
        AND (breach IS NULL OR jsonb_typeof(breach) = 'object')
        AND (latency_threshold_ms IS NULL OR latency_threshold_ms >= 0)
        AND stop_reason IN ('', 'manual', 'guardrail_breach', 'shipped')
        AND (status = 'stopped' OR stop_reason = '')
        AND length(flag_key) BETWEEN 1 AND 128 AND length(rule_id) BETWEEN 1 AND 128
        AND length(control) BETWEEN 1 AND 128 AND length(created_by) BETWEEN 1 AND 256
        AND (status = 'draft' OR started_at IS NOT NULL)
        AND (status <> 'stopped' OR stopped_at IS NOT NULL)
        AND unit IN ('customer', 'subject')
        AND allocation IN ('fixed', 'bandit')
        AND (layer = '' OR layer ~ '^[a-z][a-z0-9_-]{0,63}$')
        AND traffic BETWEEN 0 AND 10000
        AND layer_from BETWEEN 0 AND 10000 AND layer_to BETWEEN 0 AND 10000 AND layer_from <= layer_to
        AND jsonb_typeof(bandit) = 'array'
        AND (denominator_event = '' OR denominator_event ~ '^[a-z][a-z0-9_.-]{0,63}$')
        AND percentile BETWEEN 0 AND 99) NOT VALID;
  END IF;
END
$experiments$;
-- +goose StatementEnd

ALTER TABLE flag_experiments VALIDATE CONSTRAINT flag_experiments_v5_chk;
ALTER TABLE flag_experiments DROP CONSTRAINT IF EXISTS flag_experiments_v4_chk;

-- +goose Down
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $experiments$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'flag_experiments'::regclass AND conname = 'flag_experiments_v4_chk') THEN
    ALTER TABLE flag_experiments ADD CONSTRAINT flag_experiments_v4_chk CHECK (
        key ~ '^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$'
        AND metric_event ~ '^[a-z][a-z0-9_.-]{0,63}$'
        AND metric_kind IN ('conversion', 'mean', 'funnel', 'retention', 'ratio', 'percentile')
        AND status IN ('draft', 'running', 'stopped')
        AND mixing_lift > 0 AND mixing_lift <= 1
        AND jsonb_typeof(weights) = 'object' AND jsonb_typeof(min_p_values) = 'object'
        AND jsonb_typeof(min_cuped_p_values) = 'object' AND jsonb_typeof(metric_definition) = 'object'
        AND jsonb_typeof(guardrails) = 'object'
        AND (breach IS NULL OR jsonb_typeof(breach) = 'object')
        AND (latency_threshold_ms IS NULL OR latency_threshold_ms >= 0)
        AND stop_reason IN ('', 'manual', 'guardrail_breach', 'shipped')
        AND (status = 'stopped' OR stop_reason = '')
        AND length(flag_key) BETWEEN 1 AND 128 AND length(rule_id) BETWEEN 1 AND 128
        AND length(control) BETWEEN 1 AND 128 AND length(created_by) BETWEEN 1 AND 256
        AND (status = 'draft' OR started_at IS NOT NULL)
        AND (status <> 'stopped' OR stopped_at IS NOT NULL)
        AND unit IN ('customer', 'subject')
        AND allocation IN ('fixed', 'bandit')
        AND (layer = '' OR layer ~ '^[a-z][a-z0-9_-]{0,63}$')
        AND traffic BETWEEN 0 AND 10000
        AND layer_from BETWEEN 0 AND 10000 AND layer_to BETWEEN 0 AND 10000 AND layer_from <= layer_to
        AND jsonb_typeof(bandit) = 'array'
        AND (denominator_event = '' OR denominator_event ~ '^[a-z][a-z0-9_.-]{0,63}$')
        AND percentile BETWEEN 0 AND 99) NOT VALID;
  END IF;
END
$experiments$;
-- +goose StatementEnd

ALTER TABLE flag_experiments DROP CONSTRAINT IF EXISTS flag_experiments_v5_chk;
