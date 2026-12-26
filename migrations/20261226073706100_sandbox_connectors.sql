-- filename: 20261226073706100_sandbox_connectors.sql
-- migration-compat: expand
-- ADR-20261226073706: connectors that run in a customer's own network, the
-- services of them a session may reach, and the tickets a gateway writes for
-- one connection each.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_connectors (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    token_sha256 bytea NOT NULL UNIQUE CHECK (octet_length(token_sha256) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, name)
);

CREATE TABLE IF NOT EXISTS sandbox_private_services (
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    connector_id uuid NOT NULL REFERENCES sandbox_connectors(id) ON DELETE CASCADE,
    service text NOT NULL CHECK (service ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    issuer_key_id uuid,
    issued_by_account_session boolean NOT NULL DEFAULT false,
    PRIMARY KEY (sandbox_id, connector_id, service)
);
CREATE INDEX IF NOT EXISTS sandbox_private_services_connector_idx ON sandbox_private_services (connector_id);

CREATE TABLE IF NOT EXISTS sandbox_connector_dials (
    ticket_sha256 bytea PRIMARY KEY CHECK (octet_length(ticket_sha256) = 32),
    connector_id uuid NOT NULL REFERENCES sandbox_connectors(id) ON DELETE CASCADE,
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    service text NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS sandbox_connector_dials_connector_idx ON sandbox_connector_dials (connector_id);
CREATE INDEX IF NOT EXISTS sandbox_connector_dials_sandbox_idx ON sandbox_connector_dials (sandbox_id);
CREATE INDEX IF NOT EXISTS sandbox_connector_dials_expires_idx ON sandbox_connector_dials (expires_at);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_connector_dials;
DROP TABLE IF EXISTS sandbox_private_services;
DROP TABLE IF EXISTS sandbox_connectors;
