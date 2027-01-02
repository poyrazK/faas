-- filename: 20270102110000100_outbound_ai_request_log_usage_estimate.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261231150000 amendment 4: why a logged call's tokens and cost are an
-- estimate. A gateway release without it leaves the column null.
ALTER TABLE outbound_ai_request_log ADD COLUMN IF NOT EXISTS usage_estimate text;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_request_log'::regclass
        AND conname = 'outbound_ai_request_log_usage_estimate_chk') THEN
        ALTER TABLE outbound_ai_request_log ADD CONSTRAINT outbound_ai_request_log_usage_estimate_chk
        CHECK (usage_estimate IS NULL OR (outcome = 'unknown' AND usage_estimate IN ('received_text', 'run_time', 'no_answer', 'reserved_maximum'))) NOT VALID;
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_request_log DROP COLUMN IF EXISTS usage_estimate;
