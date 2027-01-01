-- filename: 20270101184514100_sandbox_bucket_mounts.sql
-- migration-compat: expand
-- ADR-20261231182920: the buckets a sandbox session reads as folders, and the
-- tickets a gateway writes to get one credential each.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_bucket_mounts (
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    position smallint NOT NULL CHECK (position BETWEEN 0 AND 15),
    bucket_id uuid NOT NULL REFERENCES object_buckets(id) ON DELETE CASCADE,
    key_prefix text NOT NULL DEFAULT '' CHECK (key_prefix = '' OR (octet_length(key_prefix) <= 512 AND left(key_prefix, 1) <> '/' AND right(key_prefix, 1) = '/')),
    mount_path text NOT NULL CHECK (left(mount_path, 1) = '/' AND octet_length(mount_path) <= 96),
    issuer_key_id uuid,
    issued_by_account_session boolean NOT NULL DEFAULT false,
    last_error_code text CHECK (last_error_code IN ('denied', 'limit', 'unavailable')),
    last_error_at timestamptz,
    PRIMARY KEY (sandbox_id, position),
    UNIQUE (sandbox_id, mount_path),
    CHECK ((last_error_code IS NULL) = (last_error_at IS NULL))
);
CREATE INDEX IF NOT EXISTS sandbox_bucket_mounts_bucket_idx ON sandbox_bucket_mounts (bucket_id);

CREATE TABLE IF NOT EXISTS sandbox_bucket_tickets (
    ticket_sha256 bytea PRIMARY KEY CHECK (octet_length(ticket_sha256) = 32),
    sandbox_id uuid NOT NULL,
    position smallint NOT NULL,
    instance_id text NOT NULL CHECK (octet_length(instance_id) BETWEEN 1 AND 128),
    expires_at timestamptz NOT NULL,
    FOREIGN KEY (sandbox_id, position) REFERENCES sandbox_bucket_mounts(sandbox_id, position) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS sandbox_bucket_tickets_mount_idx ON sandbox_bucket_tickets (sandbox_id, position);
CREATE INDEX IF NOT EXISTS sandbox_bucket_tickets_expires_idx ON sandbox_bucket_tickets (expires_at);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_bucket_tickets;
DROP TABLE IF EXISTS sandbox_bucket_mounts;
