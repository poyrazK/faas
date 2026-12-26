-- filename: 20261225220858100_sandbox_preview_domains.sql
-- migration-compat: expand
-- ADR-20261225220552: sandbox previews on a customer's own domain. apid writes the
-- domains; edgednsd writes their certificates. An older binary reads neither.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- The foreign key locks accounts briefly.
CREATE TABLE IF NOT EXISTS sandbox_preview_domains (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    domain text NOT NULL CHECK (domain = lower(domain) AND octet_length(domain) BETWEEN 3 AND 200),
    challenge_token text NOT NULL CHECK (octet_length(challenge_token) BETWEEN 16 AND 128),
    verified_at timestamptz,
    -- The TXT record has been missing or wrong since then, on a verified row.
    missing_since timestamptz,
    routing_ok boolean NOT NULL DEFAULT false,
    delegation_ok boolean NOT NULL DEFAULT false,
    checked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (account_id, domain)
);
-- Several accounts may ask for a name; one at a time holds it.
CREATE UNIQUE INDEX IF NOT EXISTS sandbox_preview_domains_verified
    ON sandbox_preview_domains (domain) WHERE verified_at IS NOT NULL;
COMMENT ON TABLE sandbox_preview_domains IS
    'ADR-20261225220552 customer domains that serve sandbox previews, written by apid.';

-- The last order's outcome and the certificate served, one row per domain.
-- The key is sealed to the preview-tls seal domain, which only the
-- control-plane gatewayd-public opens.
CREATE TABLE IF NOT EXISTS sandbox_preview_certificates (
    domain_id uuid PRIMARY KEY REFERENCES sandbox_preview_domains(id) ON DELETE CASCADE,
    ca text NOT NULL CHECK (ca IN ('letsencrypt', 'letsencrypt-staging')),
    failures integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
    last_error text NOT NULL DEFAULT '' CHECK (octet_length(last_error) <= 2048),
    attempted_at timestamptz NOT NULL DEFAULT now(),
    next_attempt_at timestamptz,
    sha256 text CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    chain_pem text CHECK (octet_length(chain_pem) BETWEEN 1 AND 65536),
    key_sealed bytea CHECK (octet_length(key_sealed) BETWEEN 1 AND 68608),
    key_kid text CHECK (octet_length(key_kid) BETWEEN 1 AND 2048),
    not_before timestamptz,
    not_after timestamptz,
    CHECK (num_nulls(sha256, chain_pem, key_sealed, key_kid, not_before, not_after) IN (0, 6))
);
COMMENT ON TABLE sandbox_preview_certificates IS
    'ADR-20261225220552 wildcard certificates of sandbox preview domains; edgednsd is the only writer.';

-- A port's chosen name on a preview domain, such as demo.preview.example.com.
-- It goes with the port; an ended session's name is free for the next one.
-- The foreign keys lock accounts and sandbox_ports briefly.
CREATE TABLE IF NOT EXISTS sandbox_preview_names (
    domain_id uuid NOT NULL REFERENCES sandbox_preview_domains(id) ON DELETE CASCADE,
    label text NOT NULL CHECK (label ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    sandbox_id uuid NOT NULL,
    port integer NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (domain_id, label),
    UNIQUE (sandbox_id, port),
    FOREIGN KEY (sandbox_id, port) REFERENCES sandbox_ports(sandbox_id, port) ON DELETE CASCADE
);
COMMENT ON TABLE sandbox_preview_names IS
    'ADR-20261225220552 chosen names of exposed sandbox ports, written by apid.';

-- +goose StatementBegin
-- As for edge_tls_certificates: a compute node must not write a certificate
-- the edge would serve. runtime-roles.sql repeats this on every converge.
DO $$
BEGIN
    IF to_regrole('faas_runtime') IS NOT NULL THEN
        REVOKE INSERT, UPDATE, DELETE ON sandbox_preview_certificates FROM faas_runtime;
    END IF;
    IF to_regrole('faas_shared') IS NOT NULL THEN
        GRANT INSERT, UPDATE, DELETE ON sandbox_preview_certificates TO faas_shared;
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_preview_names;
DROP TABLE IF EXISTS sandbox_preview_certificates;
DROP TABLE IF EXISTS sandbox_preview_domains;
