-- filename: 20270101194000100_outbound_ai_free_requests.sql
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261231150000 amendment 3: calls a provider does not charge for, such
-- as counting tokens, are counted apart from calls of unknown usage. A
-- gateway release without it leaves the column at zero.
ALTER TABLE outbound_ai_usage_daily ADD COLUMN IF NOT EXISTS free_requests bigint NOT NULL DEFAULT 0;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'outbound_ai_usage_daily'::regclass
        AND conname = 'outbound_ai_usage_daily_free_chk') THEN
        ALTER TABLE outbound_ai_usage_daily ADD CONSTRAINT outbound_ai_usage_daily_free_chk
        CHECK (free_requests >= 0 AND free_requests <= requests) NOT VALID;
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE outbound_ai_usage_daily DROP COLUMN IF EXISTS free_requests;
