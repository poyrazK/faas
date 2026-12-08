-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_routing_handler_retry_plan_wakes (
    account_id uuid PRIMARY KEY,
    plan text NOT NULL,
    upgrade_xid xid8 NOT NULL,
    upgraded_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    account_limit integer NOT NULL,
    app_limit integer NOT NULL,
    consumer_limit integer NOT NULL,
    account_slots bigint NOT NULL CHECK (account_slots >= 0),
    app_slots jsonb NOT NULL,
    consumer_slots jsonb NOT NULL
);

CREATE INDEX IF NOT EXISTS release_event_routing_handler_retry_plan_wakes_expiry_idx
    ON release_event_routing_handler_retry_plan_wakes (expires_at,account_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

DROP TABLE release_event_routing_handler_retry_plan_wakes;
-- +goose StatementEnd
