-- filename: 20261216092813180_object_replication_scrubs.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS object_replication_scrubs (
    id uuid PRIMARY KEY,
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    started_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    cursor_key text NOT NULL DEFAULT '',
    end_key text NOT NULL,
    lease_token uuid,
    lease_until timestamptz,
    bytes_read bigint NOT NULL DEFAULT 0 CHECK (bytes_read >= 0),
    verified bigint NOT NULL DEFAULT 0 CHECK (verified >= 0),
    mismatches bigint NOT NULL DEFAULT 0 CHECK (mismatches >= 0),
    unverified bigint NOT NULL DEFAULT 0 CHECK (unverified >= 0),
    deferred bigint NOT NULL DEFAULT 0 CHECK (deferred >= 0),
    unproven bigint NOT NULL DEFAULT 0 CHECK (unproven >= 0),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL)),
    CHECK (completed_at IS NULL OR lease_token IS NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS object_replication_scrub_active_idx
    ON object_replication_scrubs (policy_id) WHERE completed_at IS NULL;
CREATE INDEX IF NOT EXISTS object_replication_scrub_latest_idx
    ON object_replication_scrubs (policy_id,started_at DESC,id DESC);

CREATE TABLE IF NOT EXISTS object_replication_scrub_findings (
    scrub_id uuid NOT NULL REFERENCES object_replication_scrubs(id) ON DELETE CASCADE,
    object_key text NOT NULL CHECK (octet_length(object_key) BETWEEN 1 AND 1024),
    target_version_id uuid NOT NULL,
    code text NOT NULL CHECK (code IN ('checksum_mismatch','unverified','deferred','unproven')),
    PRIMARY KEY (scrub_id,object_key)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS object_replication_scrub_findings;
DROP TABLE IF EXISTS object_replication_scrubs;
