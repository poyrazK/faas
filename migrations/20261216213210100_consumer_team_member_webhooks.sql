-- migration-compat: expand
-- filename: 20261216213210100_consumer_team_member_webhooks.sql

-- ADR-20261209184216 §6: app webhooks gain consumer.member_joined and
-- consumer.member_removed. The outbox's event vocabulary grows by a new
-- NOT VALID check (validated next, the old one dropped after), the same
-- three steps as 20261205142239600–620.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$
DECLARE previous_expression text;
BEGIN
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app_webhook_event_outbox'::regclass
        AND conname='app_webhook_event_outbox_consumer_team_chk') THEN
        RETURN;
    END IF;
    SELECT pg_get_expr(conbin, conrelid) INTO previous_expression
    FROM pg_constraint
    WHERE conrelid='app_webhook_event_outbox'::regclass AND conname='app_webhook_event_outbox_handler_retry_protection_warn_chk';
    IF previous_expression IS NULL THEN
        -- A later vocabulary step already replaced this constraint (a replay).
        RETURN;
    END IF;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_consumer_team_chk
         CHECK (%s OR event = ANY (ARRAY[%L, %L])) NOT VALID',
        previous_expression, 'consumer.member_joined', 'consumer.member_removed');
END $$;
-- +goose StatementEnd

-- +goose Down
-- Preserve the webhook vocabulary for deliveries already queued.
SELECT 1;
