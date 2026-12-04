-- migration-compat: expand
-- filename: 20261204181835050_cumulative_canary_event_loss.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS canary_event_loss_observations (
    deployment_id uuid PRIMARY KEY REFERENCES deployment_event_subscription_intents(deployment_id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES resource_namespaces(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    active_matchers jsonb NOT NULL CHECK (jsonb_typeof(active_matchers) = 'array'),
    progress jsonb NOT NULL CHECK (jsonb_typeof(progress) = 'object'),
    stale_reason text NOT NULL DEFAULT '' CHECK (stale_reason IN ('', 'subscriptions_changed', 'history_expired'))
);
CREATE INDEX IF NOT EXISTS canary_event_loss_observations_account_idx ON canary_event_loss_observations (account_id);
CREATE INDEX IF NOT EXISTS canary_event_loss_observations_app_idx ON canary_event_loss_observations (app_id);

-- A marker survives receipt retention. The sampler can distinguish expired
-- evidence from a complete observation without retaining a second payload.
CREATE TABLE IF NOT EXISTS canary_event_loss_pending (
    deployment_id uuid NOT NULL REFERENCES canary_event_loss_observations(deployment_id) ON DELETE CASCADE,
    outbox_id bigint NOT NULL CHECK (outbox_id > 0),
    PRIMARY KEY (deployment_id, outbox_id)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TABLE canary_event_loss_pending;
DROP TABLE canary_event_loss_observations;
-- +goose StatementEnd
