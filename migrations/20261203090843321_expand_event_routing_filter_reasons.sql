-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE event_fanout_attempt_history
    ADD COLUMN IF NOT EXISTS filter_reason_code text NOT NULL DEFAULT '';
-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'event_fanout_attempt_history'::regclass
          AND conname = 'event_fanout_attempt_history_filter_reason_code_check'
    ) THEN
        ALTER TABLE event_fanout_attempt_history
            ADD CONSTRAINT event_fanout_attempt_history_filter_reason_code_check
            CHECK (filter_reason_code = '' OR (
                state = 'filtered' AND filter_reason = '' AND
                filter_reason_code IN ('content_filter_mismatch', 'subscription_disabled_or_removed')
            )) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE event_fanout_attempt_history VALIDATE CONSTRAINT event_fanout_attempt_history_filter_reason_code_check;
RESET lock_timeout;

-- +goose Down
-- The additive column remains compatible with the previous writers and preserves retained reasons.
SELECT 1;
