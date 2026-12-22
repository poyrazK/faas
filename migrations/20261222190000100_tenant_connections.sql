-- filename: 20261222190000100_tenant_connections.sql
-- migration-compat: expand

-- +goose Up
-- New tables only; the foreign keys take a brief lock on accounts and
-- platform_tenants.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261027090017 amendment 1: a seller's OAuth clients, and what their
-- customers connected with them. apid writes clients, connections and
-- attempts; outboundd writes tokens and the states an exchange ends in.
CREATE TABLE IF NOT EXISTS tenant_oauth_clients (
    id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id            uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    platform_tenant_id    uuid REFERENCES platform_tenants(id) ON DELETE CASCADE,
    provider              text NOT NULL CHECK (provider ~ '^[a-z][a-z0-9_]{1,31}$'),
    display_name          text NOT NULL CHECK (char_length(display_name) BETWEEN 1 AND 100),
    client_id             text NOT NULL CHECK (char_length(client_id) BETWEEN 1 AND 512),
    client_secret_sealed  bytea CHECK (octet_length(client_secret_sealed) BETWEEN 1 AND 16384),
    return_origins        text[] NOT NULL CHECK (cardinality(return_origins) BETWEEN 1 AND 10),
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS tenant_oauth_clients_account_idx
    ON tenant_oauth_clients (account_id, provider) WHERE platform_tenant_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS tenant_oauth_clients_tenant_idx
    ON tenant_oauth_clients (account_id, provider, platform_tenant_id) WHERE platform_tenant_id IS NOT NULL;
COMMENT ON TABLE tenant_oauth_clients IS
    'ADR-20261027090017: a seller''s OAuth client for a provider, for all its tenants or for one. The secret is sealed for outboundd.';

CREATE TABLE IF NOT EXISTS tenant_connections (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id          uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    platform_tenant_id  uuid NOT NULL REFERENCES platform_tenants(id) ON DELETE CASCADE,
    oauth_client_id     uuid NOT NULL REFERENCES tenant_oauth_clients(id) ON DELETE CASCADE,
    provider            text NOT NULL CHECK (provider ~ '^[a-z][a-z0-9_]{1,31}$'),
    scopes              text[] NOT NULL CHECK (cardinality(scopes) BETWEEN 1 AND 50),
    state               text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'active', 'refreshing', 'reconnect_required', 'revoked')),
    reason              text NOT NULL DEFAULT '' CHECK (char_length(reason) <= 64),
    tokens_sealed       bytea CHECK (octet_length(tokens_sealed) BETWEEN 1 AND 65536),
    generation          bigint NOT NULL DEFAULT 0 CHECK (generation >= 0),
    expires_at          timestamptz,
    refreshable         boolean NOT NULL DEFAULT false,
    refresh_after       timestamptz NOT NULL DEFAULT now(),
    lease_id            uuid,
    lease_until         timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    connected_at        timestamptz,
    CHECK ((state IN ('active', 'refreshing')) = (tokens_sealed IS NOT NULL)),
    CHECK ((state = 'refreshing') = (lease_id IS NOT NULL AND lease_until IS NOT NULL)),
    CHECK (state NOT IN ('active', 'refreshing') OR connected_at IS NOT NULL)
);
-- A run finds its tenant's connection by provider, so only one may be live.
CREATE UNIQUE INDEX IF NOT EXISTS tenant_connections_live_idx
    ON tenant_connections (platform_tenant_id, provider) WHERE state IN ('active', 'refreshing');
CREATE INDEX IF NOT EXISTS tenant_connections_account_idx ON tenant_connections (account_id, id);
CREATE INDEX IF NOT EXISTS tenant_connections_client_idx ON tenant_connections (oauth_client_id);
COMMENT ON TABLE tenant_connections IS
    'ADR-20261027090017: one platform tenant''s OAuth grant at a provider. Tokens are sealed for outboundd and leave no other way.';

CREATE TABLE IF NOT EXISTS tenant_connection_attempts (
    connection_id     uuid PRIMARY KEY REFERENCES tenant_connections(id) ON DELETE CASCADE,
    account_id        uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    link_sha256       text NOT NULL UNIQUE CHECK (link_sha256 ~ '^[0-9a-f]{64}$'),
    return_url        text NOT NULL CHECK (char_length(return_url) BETWEEN 1 AND 2048),
    phase             text NOT NULL DEFAULT 'open' CHECK (phase IN ('open', 'authorizing', 'exchanging', 'done')),
    state_sha256      text UNIQUE CHECK (state_sha256 ~ '^[0-9a-f]{64}$'),
    browser_sha256    text CHECK (browser_sha256 ~ '^[0-9a-f]{64}$'),
    exchange_sealed   bytea CHECK (octet_length(exchange_sealed) BETWEEN 1 AND 65536),
    lease_id          uuid,
    lease_until       timestamptz,
    expires_at        timestamptz NOT NULL,
    CHECK ((phase = 'authorizing') <= (state_sha256 IS NOT NULL AND browser_sha256 IS NOT NULL)),
    CHECK ((phase = 'exchanging') = (exchange_sealed IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS tenant_connection_attempts_expiry_idx
    ON tenant_connection_attempts (expires_at) WHERE phase <> 'done';
COMMENT ON TABLE tenant_connection_attempts IS
    'ADR-20261027090017 amendment 1: one sign-in, from the single-use link to the exchange. exchange_sealed holds the code and PKCE verifier for outboundd until it is used.';

-- Tokens to revoke at the provider. No foreign keys: the row outlives a
-- deleted connection, client, tenant or account, by at most a day.
CREATE TABLE IF NOT EXISTS tenant_connection_revocations (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    connection_id    uuid NOT NULL,
    account_id       uuid NOT NULL,
    oauth_client_id  uuid NOT NULL,
    provider         text NOT NULL,
    tokens_sealed    bytea NOT NULL CHECK (octet_length(tokens_sealed) BETWEEN 1 AND 65536),
    attempts         integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_at          timestamptz NOT NULL DEFAULT now(),
    created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS tenant_connection_revocations_next_idx ON tenant_connection_revocations (next_at);
COMMENT ON TABLE tenant_connection_revocations IS
    'ADR-20261027090017: tokens no longer used, sealed for outboundd, until it has told the provider. Filled by trigger; rows end within a day.';

CREATE INDEX IF NOT EXISTS tenant_connections_expiry_idx ON tenant_connections (expires_at) WHERE state = 'active';

-- Whatever takes tokens off a connection, a cascade included, queues them
-- for revocation. A replaced grant is left to lapse: revoking it may end
-- the new one, which the same person gave the same client.
CREATE OR REPLACE FUNCTION queue_tenant_connection_revocation() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO tenant_connection_revocations (connection_id, account_id, oauth_client_id, provider, tokens_sealed)
    VALUES (OLD.id, OLD.account_id, OLD.oauth_client_id, OLD.provider, OLD.tokens_sealed);
    RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS tenant_connections_revoke_update ON tenant_connections;
CREATE TRIGGER tenant_connections_revoke_update AFTER UPDATE ON tenant_connections
    FOR EACH ROW WHEN (OLD.tokens_sealed IS NOT NULL AND NEW.tokens_sealed IS NULL AND NEW.reason <> 'replaced')
    EXECUTE FUNCTION queue_tenant_connection_revocation();
DROP TRIGGER IF EXISTS tenant_connections_revoke_delete ON tenant_connections;
CREATE TRIGGER tenant_connections_revoke_delete AFTER DELETE ON tenant_connections
    FOR EACH ROW WHEN (OLD.tokens_sealed IS NOT NULL) EXECUTE FUNCTION queue_tenant_connection_revocation();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS tenant_connection_attempts;
DROP TABLE IF EXISTS tenant_connections;
DROP TABLE IF EXISTS tenant_connection_revocations;
DROP FUNCTION IF EXISTS queue_tenant_connection_revocation();
DROP TABLE IF EXISTS tenant_oauth_clients;
-- +goose StatementEnd
