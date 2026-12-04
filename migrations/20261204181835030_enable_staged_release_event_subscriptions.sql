-- migration-compat: expand
-- filename: 20261204181835030_enable_staged_release_event_subscriptions.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_event_subscription_intents
    DROP CONSTRAINT IF EXISTS deployment_event_subscription_intents_status_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_event_subscription_intents
    ADD CONSTRAINT deployment_event_subscription_intents_status_check
        CHECK (status IN ('prepared', 'activated', 'discarded')) NOT VALID;
-- +goose StatementEnd
