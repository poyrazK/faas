-- filename: 20261215190942271_flag_experiment_spend.sql
-- Experiments see AI cost and issues per variant (ADR-20261215190241),
-- slice 1: each unit carries the AI gateway use and the issue events its
-- customer had after first exposure, folded by the reconciler up to
-- flag_experiments.spend_through. Additive: the CHECK is added NOT VALID and
-- validated by 20261215190950073.
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE flag_experiment_units
    ADD COLUMN IF NOT EXISTS ai_requests bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS ai_tokens bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS ai_cost_millicents bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS issue_events bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS issue_days bigint NOT NULL DEFAULT 0;
ALTER TABLE flag_experiments
    ADD COLUMN IF NOT EXISTS spend_through timestamptz;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint
                   WHERE conname = 'flag_experiment_units_spend_chk' AND conrelid = 'flag_experiment_units'::regclass) THEN
        ALTER TABLE flag_experiment_units ADD CONSTRAINT flag_experiment_units_spend_chk
            CHECK (ai_requests >= 0 AND ai_tokens >= 0 AND ai_cost_millicents >= 0
                   AND issue_events >= 0 AND issue_days >= 0) NOT VALID;
    END IF;
END$$;
COMMENT ON COLUMN flag_experiments.spend_through IS
    'Last minute of AI gateway use and issue events folded into the units (ADR-20261215190241); NULL before the first fold.';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE flag_experiments
    DROP COLUMN IF EXISTS spend_through;
ALTER TABLE flag_experiment_units
    DROP CONSTRAINT IF EXISTS flag_experiment_units_spend_chk,
    DROP COLUMN IF EXISTS issue_days,
    DROP COLUMN IF EXISTS issue_events,
    DROP COLUMN IF EXISTS ai_cost_millicents,
    DROP COLUMN IF EXISTS ai_tokens,
    DROP COLUMN IF EXISTS ai_requests;
-- +goose StatementEnd
