-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

CREATE INDEX CONCURRENTLY IF NOT EXISTS release_event_routing_handler_retry_ready_wake_idx
    ON release_event_routing_handler_retry_selection_items (pending_wake_at)
    WHERE state='waiting' AND wait_reason='delivery_capacity'
        AND pending_wake_trigger IN ('slot_release','consumer_limit_increase','account_plan_upgrade')
        AND pending_wake_at=followup_due_at;

-- +goose StatementBegin
DO $index$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_index
        WHERE indexrelid=to_regclass('release_event_routing_handler_retry_ready_wake_idx')
            AND indisvalid AND indisready) THEN
        RAISE EXCEPTION 'release_event_routing_handler_retry_ready_wake_idx is invalid: DROP INDEX IF EXISTS CONCURRENTLY release_event_routing_handler_retry_ready_wake_idx and retry the migration';
    END IF;
END
$index$;
-- +goose StatementEnd

RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS release_event_routing_handler_retry_ready_wake_idx;
RESET lock_timeout;
