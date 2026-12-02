-- filename: 20261202105832100_sandbox_egress_proxies.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks accounts briefly, and the new column sandbox_sessions.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261202083459 §1: a paid account's own HTTP(S) proxies that web
-- sandbox sessions may leave through. apid is the only writer. The URL,
-- with its credentials, is sealed to the fleet recipient and bound to the
-- row's id; only its host is kept in clear, for display. Registering one
-- records who accepted the AUP addendum and when.
CREATE TABLE IF NOT EXISTS sandbox_egress_proxies (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id         uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name               text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9-]{0,62}$'),
    host               text NOT NULL CHECK (char_length(host) BETWEEN 1 AND 253),
    port               integer NOT NULL CHECK (port BETWEEN 1 AND 65535 AND port NOT IN (25, 465, 587)),
    scheme             text NOT NULL CHECK (scheme IN ('http', 'https')),
    sealed_url         bytea NOT NULL CHECK (octet_length(sealed_url) BETWEEN 1 AND 8192),
    aup_accepted_by    uuid NOT NULL,
    aup_accepted_at    timestamptz NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT sandbox_egress_proxies_account_name_key UNIQUE (account_id, name)
);
-- +goose StatementEnd
COMMENT ON TABLE sandbox_egress_proxies IS
    'ADR-20261202083459 customer egress proxies for web sandbox sessions; apid is the only writer.';
-- A web session's proxy. No foreign key: a session whose proxy was deleted
-- fails to start (egress_proxy_unavailable) instead of leaving from
-- Gregale's addresses.
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS egress_proxy_id uuid;
COMMENT ON COLUMN sandbox_sessions.egress_proxy_id IS
    'ADR-20261202083459 the customer egress proxy a web session leaves through; a missing proxy fails the session.';

-- +goose Down
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS egress_proxy_id;
DROP TABLE IF EXISTS sandbox_egress_proxies;
