-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- Keep these separate from slot releases so older workers cannot use a
-- consumer-limit increase to wake an app or account wait.
CREATE TABLE IF NOT EXISTS release_event_routing_handler_retry_consumer_increase_wakes (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id uuid NOT NULL,
    app_id uuid NOT NULL,
    subscription_id text NOT NULL,
    increase_xid xid8 NOT NULL,
    increased_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS release_event_routing_handler_retry_increase_wakes_key_idx
    ON release_event_routing_handler_retry_consumer_increase_wakes (account_id,app_id,subscription_id,increased_at,id);
CREATE INDEX IF NOT EXISTS release_event_routing_handler_retry_increase_wakes_expiry_idx
    ON release_event_routing_handler_retry_consumer_increase_wakes (expires_at,id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

DROP TABLE release_event_routing_handler_retry_consumer_increase_wakes;
-- +goose StatementEnd
