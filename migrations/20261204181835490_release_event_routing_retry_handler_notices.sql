-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_retry_handler_notices (
    batch_id uuid NOT NULL,
    position integer NOT NULL,
    account_id uuid NOT NULL,
    publisher_org_id uuid,
    queued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    processed_at timestamptz,
    PRIMARY KEY (batch_id, position),
    FOREIGN KEY (batch_id, position)
        REFERENCES release_event_routing_retry_batch_handler_replays(batch_id, position) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS release_event_routing_retry_handler_notices_due_idx
    ON release_event_routing_retry_handler_notices(queued_at, batch_id, position) WHERE processed_at IS NULL;

CREATE OR REPLACE FUNCTION queue_release_event_routing_retry_handler_notice() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO release_event_routing_retry_handler_notices(batch_id, position, account_id, publisher_org_id)
    SELECT b.id, NEW.position, publisher.account_id, publisher.org_id
    FROM release_event_routing_retry_batches b
    JOIN release_event_routing_incidents i ON i.id=b.incident_id
    JOIN release_event_windows w ON w.id=i.window_id
    JOIN apps publisher ON publisher.id=w.app_id AND publisher.status<>'deleted'
    LEFT JOIN release_event_routing_retry_batch_notices batch_notice ON batch_notice.batch_id=b.id
    WHERE b.id=NEW.batch_id AND (batch_notice.batch_id IS NULL OR
        (batch_notice.account_id=publisher.account_id AND batch_notice.publisher_org_id IS NOT DISTINCT FROM publisher.org_id))
    ON CONFLICT (batch_id, position) DO NOTHING;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE TRIGGER release_event_routing_retry_handler_notice
    AFTER UPDATE OF recorded_at ON release_event_routing_retry_batch_handler_replays
    FOR EACH ROW WHEN (OLD.recorded_at IS NULL AND NEW.recorded_at IS NOT NULL AND NEW.terminal_state IS NOT NULL)
    EXECUTE FUNCTION queue_release_event_routing_retry_handler_notice();

DO $$
DECLARE previous_expression text;
BEGIN
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app_webhook_event_outbox'::regclass
        AND conname='app_webhook_event_outbox_retry_handler_chk') THEN
        RETURN;
    END IF;
    SELECT pg_get_expr(conbin, conrelid) INTO previous_expression
    FROM pg_constraint
    WHERE conrelid='app_webhook_event_outbox'::regclass AND conname='app_webhook_event_outbox_retry_batch_chk';
    IF previous_expression IS NULL THEN
        -- A later vocabulary step already replaced this constraint (a replay).
        RETURN;
    END IF;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_retry_handler_chk
         CHECK (%s OR event = %L) NOT VALID',
        previous_expression, 'deployment.event_routing_retry_handler_finished');
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER release_event_routing_retry_handler_notice ON release_event_routing_retry_batch_handler_replays;
DROP FUNCTION queue_release_event_routing_retry_handler_notice();
DROP TABLE release_event_routing_retry_handler_notices;
-- +goose StatementEnd
