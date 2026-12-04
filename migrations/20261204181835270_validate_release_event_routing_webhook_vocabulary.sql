-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox VALIDATE CONSTRAINT app_webhook_event_outbox_event_routing_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM app_webhook_event_outbox
WHERE event IN ('deployment.event_loss_detected', 'deployment.event_execution_failed',
                'deployment.event_routing_drift_detected', 'deployment.event_routing_restored');
ALTER TABLE app_webhook_event_outbox VALIDATE CONSTRAINT app_webhook_event_outbox_event_chk;
