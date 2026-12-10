-- filename: 20261210120000300_api_consumer_email_optouts.sql
-- migration-compat: expand
-- ADR-20261209184217 §5: a consumer's one-click unsubscribe from one app's
-- email.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS api_consumer_email_optouts (
    app_id      uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    consumer_id uuid NOT NULL REFERENCES api_consumers(id) ON DELETE CASCADE,
    account_id  uuid NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (app_id, consumer_id)
);
CREATE INDEX IF NOT EXISTS api_consumer_email_optouts_consumer_idx ON api_consumer_email_optouts (consumer_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS api_consumer_email_optouts;
