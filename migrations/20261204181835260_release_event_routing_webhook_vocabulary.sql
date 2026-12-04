-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE previous_expression text;
BEGIN
    SELECT pg_get_expr(conbin, conrelid) INTO STRICT previous_expression
    FROM pg_constraint
    WHERE conrelid = 'app_webhook_event_outbox'::regclass AND conname = 'app_webhook_event_outbox_event_chk';
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_event_routing_chk
         CHECK (%s OR event = %L OR event = %L OR event = %L OR event = %L) NOT VALID',
        previous_expression, 'deployment.event_loss_detected', 'deployment.event_execution_failed',
        'deployment.event_routing_drift_detected', 'deployment.event_routing_restored');
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT app_webhook_event_outbox_event_routing_chk;
