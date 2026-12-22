-- filename: 20261222132013200_agent_a2a_push.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 5b-3: A2A push notifications. A caller of an
-- inbound A2A task registers webhook URLs on it; apid POSTs the task to each
-- whenever its A2A state or input turn changes. delivered_key is the last
-- (state, turn) delivered; credentials are sealed. Configs go with the task.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_a2a_push_configs (
    handoff_id uuid NOT NULL REFERENCES agent_handoffs(id) ON DELETE CASCADE,
    config_id text NOT NULL CHECK (char_length(config_id) BETWEEN 1 AND 128),
    consumer_id uuid NOT NULL,
    url text NOT NULL CHECK (char_length(url) BETWEEN 8 AND 2048 AND url ~ '^https?://'),
    token text NOT NULL DEFAULT '' CHECK (char_length(token) <= 512),
    auth_scheme text NOT NULL DEFAULT '' CHECK (auth_scheme IN ('', 'Bearer', 'Basic')),
    credentials bytea CHECK (credentials IS NULL OR octet_length(credentials) <= 2304),
    created_at timestamptz NOT NULL,
    delivered_key text NOT NULL DEFAULT '' CHECK (char_length(delivered_key) <= 64),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts BETWEEN 0 AND 16),
    next_attempt_at timestamptz,
    last_status integer NOT NULL DEFAULT 0 CHECK (last_status BETWEEN 0 AND 599),
    PRIMARY KEY (handoff_id, config_id),
    CHECK ((auth_scheme = '') = (credentials IS NULL))
);
CREATE INDEX IF NOT EXISTS agent_a2a_push_due_idx ON agent_a2a_push_configs (next_attempt_at) WHERE next_attempt_at IS NOT NULL;
-- +goose StatementEnd
-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_a2a_push_configs;
