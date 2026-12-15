-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    -- A later vocabulary step drops this constraint once it is replaced (a replay).
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app_webhook_event_outbox'::regclass
        AND conname='app_webhook_event_outbox_handler_retry_selection_chk') THEN
        ALTER TABLE app_webhook_event_outbox VALIDATE CONSTRAINT app_webhook_event_outbox_handler_retry_selection_chk;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SELECT 1;
