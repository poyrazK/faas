-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_handler_retry_selection_notices (
    selection_id uuid PRIMARY KEY REFERENCES release_event_routing_handler_retry_selections(id) ON DELETE CASCADE,
    publisher_org_id uuid,
    next_check_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    processed_at timestamptz
);

CREATE INDEX IF NOT EXISTS release_event_routing_handler_selection_notices_due_idx
    ON release_event_routing_handler_retry_selection_notices(next_check_at,selection_id) WHERE processed_at IS NULL;

DO $$
DECLARE previous_expression text;
BEGIN
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app_webhook_event_outbox'::regclass
        AND conname='app_webhook_event_outbox_handler_retry_selection_chk') THEN
        RETURN;
    END IF;
    SELECT pg_get_expr(conbin, conrelid) INTO previous_expression
    FROM pg_constraint
    WHERE conrelid='app_webhook_event_outbox'::regclass AND conname='app_webhook_event_outbox_retry_handler_chk';
    IF previous_expression IS NULL THEN
        -- A later vocabulary step already replaced this constraint (a replay).
        RETURN;
    END IF;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_handler_retry_selection_chk
         CHECK (%s OR event = %L) NOT VALID',
        previous_expression, 'deployment.event_routing_handler_retry_selection_finished');
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- Keep pending webhook deliveries compatible with older binaries.
DROP TABLE release_event_routing_handler_retry_selection_notices;
