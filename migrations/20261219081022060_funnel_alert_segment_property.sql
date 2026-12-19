-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

ALTER TABLE saved_insights
    ADD COLUMN IF NOT EXISTS alert_segment_property text NOT NULL DEFAULT '';

-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'saved_insights'::regclass AND conname = 'saved_insights_alert_segment_chk'
    ) THEN
        ALTER TABLE saved_insights
            ADD CONSTRAINT saved_insights_alert_segment_chk CHECK (
                alert_segment_property = '' OR alert_segment_property ~ '^[a-z][a-z0-9_]{0,63}$'
            ) NOT VALID;
    END IF;
END
$migration$;
-- +goose StatementEnd

ALTER TABLE saved_insights VALIDATE CONSTRAINT saved_insights_alert_segment_chk;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';

ALTER TABLE saved_insights
    DROP CONSTRAINT IF EXISTS saved_insights_alert_segment_chk,
    DROP COLUMN IF EXISTS alert_segment_property;
RESET lock_timeout;
