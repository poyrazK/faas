-- filename: 20261216175120160_object_replication_source_audits.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS object_replication_source_audits (
    id uuid PRIMARY KEY,
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    started_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    key_marker text NOT NULL DEFAULT '',
    version_marker text NOT NULL DEFAULT '',
    last_reviewed_key text NOT NULL DEFAULT '',
    pages bigint NOT NULL DEFAULT 0 CHECK (pages >= 0),
    versions_scanned bigint NOT NULL DEFAULT 0 CHECK (versions_scanned >= 0),
    current_skipped bigint NOT NULL DEFAULT 0 CHECK (current_skipped >= 0),
    replicated bigint NOT NULL DEFAULT 0 CHECK (replicated >= 0),
    queued bigint NOT NULL DEFAULT 0 CHECK (queued >= 0),
    blocked bigint NOT NULL DEFAULT 0 CHECK (blocked >= 0),
    gaps bigint NOT NULL DEFAULT 0 CHECK (gaps >= 0),
    deferred bigint NOT NULL DEFAULT 0 CHECK (deferred >= 0),
    unverified bigint NOT NULL DEFAULT 0 CHECK (unverified >= 0),
    CHECK (key_marker<>'' OR version_marker='')
);
CREATE UNIQUE INDEX IF NOT EXISTS object_replication_source_audit_active_idx
    ON object_replication_source_audits (policy_id) WHERE completed_at IS NULL;
CREATE INDEX IF NOT EXISTS object_replication_source_audit_latest_idx
    ON object_replication_source_audits (policy_id,started_at DESC,id DESC);

CREATE TABLE IF NOT EXISTS object_replication_source_audit_boundaries (
    audit_id uuid NOT NULL REFERENCES object_replication_source_audits(id) ON DELETE CASCADE,
    key_marker text NOT NULL CHECK (octet_length(key_marker) BETWEEN 1 AND 1024),
    version_marker text NOT NULL,
    PRIMARY KEY (audit_id,key_marker,version_marker)
);
CREATE TABLE IF NOT EXISTS object_replication_source_audit_findings (
    audit_id uuid NOT NULL REFERENCES object_replication_source_audits(id) ON DELETE CASCADE,
    object_key text NOT NULL CHECK (octet_length(object_key) BETWEEN 1 AND 1024),
    source_version_id uuid NOT NULL,
    code text NOT NULL CHECK (code IN ('gap','deferred','unverified')),
    PRIMARY KEY (audit_id,object_key)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS object_replication_source_audit_findings;
DROP TABLE IF EXISTS object_replication_source_audit_boundaries;
DROP TABLE IF EXISTS object_replication_source_audits;
