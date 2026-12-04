-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    -- A later vocabulary step drops this constraint once it is replaced (a replay).
    IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='app_webhook_event_outbox'::regclass
        AND conname='app_webhook_event_outbox_event_routing_chk') THEN
        ALTER TABLE app_webhook_event_outbox VALIDATE CONSTRAINT app_webhook_event_outbox_event_routing_chk;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM app_webhook_event_outbox
WHERE event IN ('deployment.event_loss_detected', 'deployment.event_execution_failed',
                'deployment.event_routing_drift_detected', 'deployment.event_routing_restored');
ALTER TABLE app_webhook_event_outbox VALIDATE CONSTRAINT app_webhook_event_outbox_event_chk;
