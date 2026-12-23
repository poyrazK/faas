-- Compile-time projection of migration 20261223115149100 and of the columns
-- read from accounts and platform_tenants. It never runs against a database.
CREATE TABLE accounts (id uuid PRIMARY KEY, status text NOT NULL);
CREATE TABLE platform_tenants (id uuid PRIMARY KEY, account_id uuid NOT NULL, external_ref text NOT NULL, name text NOT NULL, status text NOT NULL);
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
