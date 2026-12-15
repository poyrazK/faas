-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_event_routing_handler_retry_selections
    ADD COLUMN IF NOT EXISTS protection_warning_processed_at timestamptz;
CREATE INDEX IF NOT EXISTS release_event_routing_followup_protection_warn_due_idx
    ON release_event_routing_handler_retry_selections (receipt_protection_until,id)
    WHERE protection_warning_processed_at IS NULL AND receipt_protection_until IS NOT NULL;

DO $$
DECLARE previous_expression text;
BEGIN
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app_webhook_event_outbox'::regclass
        AND conname='app_webhook_event_outbox_handler_retry_protection_warn_chk') THEN
        RETURN;
    END IF;
    SELECT pg_get_expr(conbin, conrelid) INTO previous_expression
    FROM pg_constraint
    WHERE conrelid='app_webhook_event_outbox'::regclass AND conname='app_webhook_event_outbox_handler_retry_selection_chk';
    IF previous_expression IS NULL THEN
        -- A later vocabulary step already replaced this constraint (a replay).
        RETURN;
    END IF;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_handler_retry_protection_warn_chk
         CHECK (%s OR event = %L) NOT VALID',
        previous_expression, 'deployment.event_routing_handler_retry_protection_expiring');
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- Preserve the webhook vocabulary for deliveries already queued.
DROP INDEX release_event_routing_followup_protection_warn_due_idx;
ALTER TABLE release_event_routing_handler_retry_selections DROP COLUMN protection_warning_processed_at;
