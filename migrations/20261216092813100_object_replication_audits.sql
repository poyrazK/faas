-- filename: 20261216092813100_object_replication_audits.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS object_replication_audits (
    id uuid PRIMARY KEY,
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    started_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    cursor_key text NOT NULL DEFAULT '',
    end_key text NOT NULL,
    pages bigint NOT NULL DEFAULT 0 CHECK (pages >= 0),
    keys_reviewed bigint NOT NULL DEFAULT 0 CHECK (keys_reviewed >= 0),
    matched bigint NOT NULL DEFAULT 0 CHECK (matched >= 0),
    missing bigint NOT NULL DEFAULT 0 CHECK (missing >= 0),
    head_changed bigint NOT NULL DEFAULT 0 CHECK (head_changed >= 0),
    unverified bigint NOT NULL DEFAULT 0 CHECK (unverified >= 0),
    deferred bigint NOT NULL DEFAULT 0 CHECK (deferred >= 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS object_replication_audit_active_idx
    ON object_replication_audits (policy_id) WHERE completed_at IS NULL;
CREATE INDEX IF NOT EXISTS object_replication_audit_latest_idx
    ON object_replication_audits (policy_id, started_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS object_replication_audit_findings (
    audit_id uuid NOT NULL REFERENCES object_replication_audits(id) ON DELETE CASCADE,
    object_key text NOT NULL CHECK (octet_length(object_key) BETWEEN 1 AND 1024),
    code text NOT NULL CHECK (code IN ('missing','head_changed','unverified','deferred')),
    expected_version_id uuid NOT NULL,
    expected_delete_marker boolean NOT NULL,
    observed_version_id text NOT NULL,
    observed_delete_marker boolean NOT NULL,
    PRIMARY KEY (audit_id, object_key)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS object_replication_audit_findings;
DROP TABLE IF EXISTS object_replication_audits;
