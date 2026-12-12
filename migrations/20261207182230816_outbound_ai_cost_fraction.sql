-- filename: 20261207182230816_outbound_ai_cost_fraction.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261207081550: a settled AI call keeps its cost below one millicent
-- in its caller/model day, in 1/60,000,000 millicent, and the day counts a
-- millicent each time the remainders fill one, instead of every call
-- rounding up. A gateway release without it leaves the column at zero.
ALTER TABLE outbound_ai_usage_daily ADD COLUMN IF NOT EXISTS cost_fraction bigint NOT NULL DEFAULT 0;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_usage_daily'::regclass
        AND conname = 'outbound_ai_usage_daily_cost_fraction_check') THEN
        ALTER TABLE outbound_ai_usage_daily ADD CONSTRAINT outbound_ai_usage_daily_cost_fraction_check
        CHECK (cost_fraction >= 0 AND cost_fraction < 60000000) NOT VALID;
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_usage_daily DROP COLUMN cost_fraction;
