-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT IF EXISTS app_webhook_event_outbox_event_chk;

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$
DECLARE widened_expression text;
DECLARE previous_expression text;
BEGIN
    SELECT pg_get_expr(conbin, conrelid) INTO STRICT widened_expression
    FROM pg_constraint
    WHERE conrelid = 'app_webhook_event_outbox'::regclass AND conname = 'app_webhook_event_outbox_event_routing_chk';
    previous_expression := replace(widened_expression,
        format(' OR (event = %L::text) OR (event = %L::text) OR (event = %L::text) OR (event = %L::text)',
            'deployment.event_loss_detected', 'deployment.event_execution_failed',
            'deployment.event_routing_drift_detected', 'deployment.event_routing_restored'), '');
    IF previous_expression = widened_expression THEN
        RAISE EXCEPTION 'could not restore the previous webhook event vocabulary';
    END IF;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_event_chk CHECK (%s) NOT VALID',
        previous_expression);
END $$;
-- +goose StatementEnd
