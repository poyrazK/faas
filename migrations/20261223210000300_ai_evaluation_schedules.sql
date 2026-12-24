-- filename: 20261223210000300_ai_evaluation_schedules.sql
-- migration-compat: expand
-- ADR-20261223220000: samples of up to 200 calls, and schedules that repeat
-- an evaluation of a route target on newly captured calls. The widened
-- checks replace the ADR-1431 ones online under new names: added NOT VALID,
-- validated, then the old ones dropped, each step guarded so a rerun
-- converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluations
    ADD COLUMN IF NOT EXISTS scheduled boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS samples_after timestamptz,
    ADD COLUMN IF NOT EXISTS candidate_integration_id uuid,
    ADD COLUMN IF NOT EXISTS candidate_model text;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_evaluations'::regclass AND conname = 'outbound_ai_evaluations_config_v2_chk') THEN
  ALTER TABLE outbound_ai_evaluations ADD CONSTRAINT outbound_ai_evaluations_config_v2_chk
        CHECK (position BETWEEN 2 AND 5 AND sample_size BETWEEN 1 AND 200 AND max_loss_rate BETWEEN 0 AND 100
               AND length(judge_model) BETWEEN 1 AND 128 AND judge_model ~ '^[ -~]+$'
               AND (canary IS NULL OR (jsonb_typeof(canary) = 'object' AND octet_length(canary::text) <= 1024))) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_evaluations'::regclass AND conname = 'outbound_ai_evaluations_counts_v2_chk') THEN
  ALTER TABLE outbound_ai_evaluations ADD CONSTRAINT outbound_ai_evaluations_counts_v2_chk
        CHECK (samples BETWEEN 0 AND 200 AND wins >= 0 AND ties >= 0 AND losses >= 0 AND candidate_errors >= 0
               AND judge_errors >= 0 AND wins + ties + losses + candidate_errors <= samples
               AND baseline_cost_millicents >= 0 AND candidate_cost_millicents >= 0
               AND baseline_ttfb_ms_total >= 0 AND baseline_ttfb_calls >= 0
               AND candidate_ttfb_ms_total >= 0 AND candidate_ttfb_calls >= 0) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_evaluation_items'::regclass AND conname = 'outbound_ai_evaluation_items_v2_chk') THEN
  ALTER TABLE outbound_ai_evaluation_items ADD CONSTRAINT outbound_ai_evaluation_items_v2_chk
        CHECK (ordinal BETWEEN 0 AND 199
               AND verdict IN ('win', 'tie', 'loss', 'candidate_error', 'judge_error')
               AND (candidate_status IS NULL OR candidate_status BETWEEN 100 AND 599)
               AND candidate_cost_millicents >= 0 AND baseline_cost_millicents >= 0
               AND (candidate_ttfb_ms IS NULL OR candidate_ttfb_ms >= 0)
               AND (baseline_ttfb_ms IS NULL OR baseline_ttfb_ms >= 0)
               AND octet_length(baseline_output_text) <= 4096 AND octet_length(candidate_output_text) <= 4096) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluations VALIDATE CONSTRAINT outbound_ai_evaluations_config_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluations VALIDATE CONSTRAINT outbound_ai_evaluations_counts_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluation_items VALIDATE CONSTRAINT outbound_ai_evaluation_items_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluations DROP CONSTRAINT IF EXISTS outbound_ai_evaluations_config_chk,
    DROP CONSTRAINT IF EXISTS outbound_ai_evaluations_counts_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluation_items DROP CONSTRAINT IF EXISTS outbound_ai_evaluation_items_chk;
-- +goose StatementEnd
-- +goose StatementBegin
-- The candidate is kept as it was when the schedule was set: a changed
-- target pauses the schedule instead of spending on another model. Its
-- evaluations carry it too. judged_until moves only when one finishes, so
-- calls of a failed run are judged by the next.
CREATE TABLE IF NOT EXISTS outbound_ai_evaluation_schedules (
    route_id uuid NOT NULL REFERENCES outbound_ai_routes(id) ON DELETE CASCADE,
    position smallint NOT NULL,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    candidate_integration_id uuid NOT NULL,
    candidate_model text NOT NULL DEFAULT '',
    judge_integration_id uuid NOT NULL,
    judge_model text NOT NULL,
    sample_size smallint NOT NULL,
    max_loss_rate smallint NOT NULL,
    every_hours smallint NOT NULL,
    paused_reason text,
    skip_reason text,
    last_evaluation_id uuid REFERENCES outbound_ai_evaluations(id) ON DELETE SET NULL,
    last_run_at timestamptz,
    judged_until timestamptz,
    next_run_at timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (route_id, position),
    CONSTRAINT outbound_ai_evaluation_schedules_config_chk
        CHECK (position BETWEEN 2 AND 5 AND sample_size BETWEEN 1 AND 200 AND max_loss_rate BETWEEN 0 AND 100
               AND every_hours BETWEEN 6 AND 168 AND length(candidate_model) <= 256
               AND length(judge_model) BETWEEN 1 AND 128 AND judge_model ~ '^[ -~]+$'),
    CONSTRAINT outbound_ai_evaluation_schedules_reasons_chk
        CHECK ((paused_reason IS NULL OR paused_reason IN ('target_changed', 'judge_unavailable'))
               AND (skip_reason IS NULL OR skip_reason IN ('no_new_calls', 'still_running', 'daily_limit', 'account_unavailable')))
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS outbound_ai_evaluation_schedules_due_idx
    ON outbound_ai_evaluation_schedules (next_run_at) WHERE paused_reason IS NULL;
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM outbound_ai_evaluations WHERE sample_size > 50 OR samples > 50) THEN
  RAISE EXCEPTION 'delete AI evaluations of more than 50 calls before rolling back this migration';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_evaluations'::regclass AND conname = 'outbound_ai_evaluations_config_chk') THEN
  ALTER TABLE outbound_ai_evaluations ADD CONSTRAINT outbound_ai_evaluations_config_chk
        CHECK (position BETWEEN 2 AND 5 AND sample_size BETWEEN 1 AND 50 AND max_loss_rate BETWEEN 0 AND 100
               AND length(judge_model) BETWEEN 1 AND 128 AND judge_model ~ '^[ -~]+$'
               AND (canary IS NULL OR (jsonb_typeof(canary) = 'object' AND octet_length(canary::text) <= 1024))) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_evaluations'::regclass AND conname = 'outbound_ai_evaluations_counts_chk') THEN
  ALTER TABLE outbound_ai_evaluations ADD CONSTRAINT outbound_ai_evaluations_counts_chk
        CHECK (samples BETWEEN 0 AND 50 AND wins >= 0 AND ties >= 0 AND losses >= 0 AND candidate_errors >= 0
               AND judge_errors >= 0 AND wins + ties + losses + candidate_errors <= samples
               AND baseline_cost_millicents >= 0 AND candidate_cost_millicents >= 0
               AND baseline_ttfb_ms_total >= 0 AND baseline_ttfb_calls >= 0
               AND candidate_ttfb_ms_total >= 0 AND candidate_ttfb_calls >= 0) NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_evaluation_items'::regclass AND conname = 'outbound_ai_evaluation_items_chk') THEN
  ALTER TABLE outbound_ai_evaluation_items ADD CONSTRAINT outbound_ai_evaluation_items_chk
        CHECK (ordinal BETWEEN 0 AND 49
               AND verdict IN ('win', 'tie', 'loss', 'candidate_error', 'judge_error')
               AND (candidate_status IS NULL OR candidate_status BETWEEN 100 AND 599)
               AND candidate_cost_millicents >= 0 AND baseline_cost_millicents >= 0
               AND (candidate_ttfb_ms IS NULL OR candidate_ttfb_ms >= 0)
               AND (baseline_ttfb_ms IS NULL OR baseline_ttfb_ms >= 0)
               AND octet_length(baseline_output_text) <= 4096 AND octet_length(candidate_output_text) <= 4096) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluations VALIDATE CONSTRAINT outbound_ai_evaluations_config_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluations VALIDATE CONSTRAINT outbound_ai_evaluations_counts_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluation_items VALIDATE CONSTRAINT outbound_ai_evaluation_items_chk;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS outbound_ai_evaluation_schedules;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluations DROP CONSTRAINT IF EXISTS outbound_ai_evaluations_config_v2_chk,
    DROP CONSTRAINT IF EXISTS outbound_ai_evaluations_counts_v2_chk,
    DROP COLUMN IF EXISTS candidate_model,
    DROP COLUMN IF EXISTS candidate_integration_id,
    DROP COLUMN IF EXISTS samples_after,
    DROP COLUMN IF EXISTS scheduled;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbound_ai_evaluation_items DROP CONSTRAINT IF EXISTS outbound_ai_evaluation_items_v2_chk;
-- +goose StatementEnd
