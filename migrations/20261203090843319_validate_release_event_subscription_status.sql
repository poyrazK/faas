-- migration-compat: expand
-- filename: 20261203090843319_validate_release_event_subscription_status.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE deployment_event_subscription_intents
    VALIDATE CONSTRAINT deployment_event_subscription_intents_release_status_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd
