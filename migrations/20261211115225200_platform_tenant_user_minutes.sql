-- migration-compat: expand
-- filename: 20261211115225200_platform_tenant_user_minutes.sql

-- ADR-20261209093623 slice 3: users as digests. When a verified JWT rule
-- attributes a request to a platform tenant, the gateway sends SHA-256 of
-- the token's sub, never the sub itself, and apid stores only an HMAC of
-- that hash under a per-account key. The digest does not identify a person
-- outside the account. apid is the only writer of both tables; meterd
-- deletes user minutes after 90 days.

-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS account_subject_keys (
    account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    -- The 32-byte key, sealed to the account seal domain: only apid opens it
    -- (ADR 20261022111812).
    key_sealed bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT account_subject_keys_key_sealed_chk CHECK (octet_length(key_sealed) BETWEEN 1 AND 4096)
);

CREATE TABLE IF NOT EXISTS platform_tenant_user_minutes (
    account_id         uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    platform_tenant_id uuid NOT NULL,
    app_id             uuid NOT NULL,
    subject_digest     bytea NOT NULL,
    window_start       timestamptz NOT NULL,
    request_count      bigint NOT NULL DEFAULT 0,
    error_count        bigint NOT NULL DEFAULT 0,
    updated_at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, platform_tenant_id, app_id, window_start, subject_digest),
    CONSTRAINT platform_tenant_user_minutes_digest_chk CHECK (octet_length(subject_digest) = 32),
    CONSTRAINT platform_tenant_user_minutes_counts_chk CHECK (request_count >= 0 AND error_count >= 0 AND error_count <= request_count)
);
CREATE INDEX IF NOT EXISTS platform_tenant_user_minutes_subject_idx
  ON platform_tenant_user_minutes (account_id, subject_digest, window_start);
CREATE INDEX IF NOT EXISTS platform_tenant_user_minutes_window_idx
  ON platform_tenant_user_minutes (window_start);

COMMENT ON TABLE account_subject_keys IS
  'Per-account HMAC key for end-user subject digests, sealed to the account seal domain (ADR-20261209093623).';
COMMENT ON TABLE platform_tenant_user_minutes IS
  'Requests per platform tenant end user (subject digest) per app per minute (ADR-20261209093623).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS platform_tenant_user_minutes;
DROP TABLE IF EXISTS account_subject_keys;
