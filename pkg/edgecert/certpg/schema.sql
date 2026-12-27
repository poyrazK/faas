-- Projection of migration 20261104133714242 (ADR-20261103163954 §3).
CREATE TABLE edge_tls_certificates (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    names       text[]      NOT NULL CHECK (cardinality(names) BETWEEN 1 AND 10),
    ca          text        NOT NULL CHECK (ca IN ('letsencrypt', 'letsencrypt-staging')),
    account_uri text        NOT NULL CHECK (account_uri ~ '^https://' AND octet_length(account_uri) <= 512),
    serial      text        NOT NULL CHECK (serial ~ '^[0-9a-f]{1,64}$'),
    sha256      text        NOT NULL UNIQUE CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    chain_pem   text        NOT NULL CHECK (octet_length(chain_pem) BETWEEN 1 AND 65536),
    key_sealed  bytea       NOT NULL CHECK (octet_length(key_sealed) BETWEEN 1 AND 65536),
    key_kid     text        NOT NULL CHECK (octet_length(key_kid) BETWEEN 1 AND 256),
    not_before  timestamptz NOT NULL CHECK (isfinite(not_before)),
    not_after   timestamptz NOT NULL CHECK (isfinite(not_after) AND not_after > not_before),
    issued_at   timestamptz NOT NULL DEFAULT now() CHECK (isfinite(issued_at))
);
CREATE INDEX edge_tls_certificates_names_not_after ON edge_tls_certificates (names, not_after DESC);
-- Projection of migration 20261225220858100 (sandbox preview domains).
CREATE TABLE sandbox_preview_domains (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 account_id uuid NOT NULL,
 domain text NOT NULL,
 challenge_token text NOT NULL,
 verified_at timestamptz,
 missing_since timestamptz,
 routing_ok boolean NOT NULL DEFAULT false,
 delegation_ok boolean NOT NULL DEFAULT false,
 checked_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (account_id, domain)
);
CREATE UNIQUE INDEX sandbox_preview_domains_verified ON sandbox_preview_domains (domain) WHERE verified_at IS NOT NULL;
CREATE TABLE sandbox_preview_certificates (
 domain_id uuid PRIMARY KEY REFERENCES sandbox_preview_domains(id) ON DELETE CASCADE,
 ca text NOT NULL,
 failures integer NOT NULL DEFAULT 0,
 last_error text NOT NULL DEFAULT '',
 attempted_at timestamptz NOT NULL DEFAULT now(),
 next_attempt_at timestamptz,
 sha256 text,
 chain_pem text,
 key_sealed bytea,
 key_kid text,
 not_before timestamptz,
 not_after timestamptz
);
-- Projection of the columns read from accounts.
CREATE TABLE accounts (id uuid PRIMARY KEY, plan text NOT NULL);
