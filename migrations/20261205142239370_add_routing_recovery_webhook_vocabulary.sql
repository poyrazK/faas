-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE previous_expression text;
BEGIN
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app_webhook_event_outbox'::regclass
        AND conname='app_webhook_event_outbox_routing_recovery_chk') THEN
        RETURN;
    END IF;
    SELECT pg_get_expr(conbin, conrelid) INTO previous_expression
    FROM pg_constraint
    WHERE conrelid='app_webhook_event_outbox'::regclass AND conname='app_webhook_event_outbox_receipt_watch_chk';
    IF previous_expression IS NULL THEN
        -- A later vocabulary step already replaced this constraint (a replay).
        RETURN;
    END IF;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_routing_recovery_chk
         CHECK (%s OR event = %L) NOT VALID',
        previous_expression, 'deployment.event_routing_recovery_finished');
END $$;
-- +goose StatementEnd

-- +goose Down
-- Preserve the widened vocabulary for queued deliveries across a rollback.
SELECT 1;
