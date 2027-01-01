-- filename: 20270101184322100_sandbox_private_calls.sql
-- migration-compat: expand
-- ADR-20270101075000: a sandbox session's private calls by minute, and each
-- one refused. gatewayd-internal writes both; agentd deletes them at
-- expires_at, the retention of the session's plan.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_private_calls (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    minute timestamptz NOT NULL,
    direction text NOT NULL CHECK (direction IN ('out', 'in')),
    kind text NOT NULL CHECK (kind IN ('app', 'sandbox', 'connector')),
    peer_id text NOT NULL CHECK (char_length(peer_id) <= 64),
    peer text NOT NULL CHECK (char_length(peer) <= 253),
    environment text NOT NULL CHECK (char_length(environment) <= 253),
    port integer NOT NULL CHECK (port BETWEEN 0 AND 65535),
    result text NOT NULL CHECK (result IN ('allowed', 'failed', 'refused')),
    calls bigint NOT NULL CHECK (calls >= 0),
    responses_2xx bigint NOT NULL CHECK (responses_2xx >= 0),
    responses_3xx bigint NOT NULL CHECK (responses_3xx >= 0),
    responses_4xx bigint NOT NULL CHECK (responses_4xx >= 0),
    responses_5xx bigint NOT NULL CHECK (responses_5xx >= 0),
    bytes_up bigint NOT NULL CHECK (bytes_up >= 0),
    bytes_down bigint NOT NULL CHECK (bytes_down >= 0),
    expires_at timestamptz NOT NULL,
    CONSTRAINT sandbox_private_calls_group_key UNIQUE (sandbox_id, minute, direction, kind, peer_id, peer, environment, port, result)
);
CREATE INDEX IF NOT EXISTS sandbox_private_calls_app_idx ON sandbox_private_calls (peer_id, minute, id) WHERE kind = 'app';
CREATE INDEX IF NOT EXISTS sandbox_private_calls_expires_idx ON sandbox_private_calls (expires_at);

CREATE TABLE IF NOT EXISTS sandbox_private_refusals (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    refused_at timestamptz NOT NULL,
    direction text NOT NULL CHECK (direction IN ('out', 'in')),
    kind text NOT NULL CHECK (kind IN ('app', 'sandbox', 'connector')),
    peer_id text NOT NULL CHECK (char_length(peer_id) <= 64),
    peer text NOT NULL CHECK (char_length(peer) <= 253),
    environment text NOT NULL CHECK (char_length(environment) <= 253),
    port integer NOT NULL CHECK (port BETWEEN 0 AND 65535),
    reason text NOT NULL CHECK (reason IN ('not_granted', 'app_refuses', 'not_running', 'not_connected', 'port', 'rate_limit', 'connection_limit', 'unavailable')),
    attempts bigint NOT NULL CHECK (attempts > 0),
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS sandbox_private_refusals_sandbox_idx ON sandbox_private_refusals (sandbox_id, id);
CREATE INDEX IF NOT EXISTS sandbox_private_refusals_app_idx ON sandbox_private_refusals (peer_id, id) WHERE kind = 'app';
CREATE INDEX IF NOT EXISTS sandbox_private_refusals_expires_idx ON sandbox_private_refusals (expires_at);

COMMENT ON TABLE sandbox_private_calls IS 'Sandbox sessions'' private calls by minute, peer and port, from the session''s side, written by gatewayd-internal. peer_id is an app''s or a session''s id. A refused row counts refusals past the kept ones.';
COMMENT ON TABLE sandbox_private_refusals IS 'Private calls of sandbox sessions that were refused, equal ones within a report together, written by gatewayd-internal.';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_private_refusals;
DROP TABLE IF EXISTS sandbox_private_calls;
