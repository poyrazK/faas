-- filename: 20261219105149110_object_replication_repairs.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS object_replication_repairs (
    id uuid PRIMARY KEY,
    policy_id uuid NOT NULL REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    audit_id uuid NOT NULL,
    object_key text NOT NULL CHECK (octet_length(object_key) BETWEEN 1 AND 1024),
    source_version_id uuid NOT NULL,
    source_etag text NOT NULL CHECK (octet_length(source_etag) BETWEEN 3 AND 256),
    size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 0 AND 67108864),
    missing_target_version_id uuid NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','completed','superseded','blocked')),
    enqueued_at timestamptz NOT NULL DEFAULT now(),
    available_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    confirmed_failures integer NOT NULL DEFAULT 0 CHECK (confirmed_failures >= 0),
    retry_streak integer NOT NULL DEFAULT 0 CHECK (retry_streak >= 0),
    error_code text NOT NULL DEFAULT '',
    upload_id uuid,
    payload_proof jsonb,
    target_version_id uuid,
    FOREIGN KEY (audit_id,object_key) REFERENCES object_replication_audit_findings(audit_id,object_key) ON DELETE CASCADE,
    UNIQUE (policy_id,object_key,missing_target_version_id),
    CHECK ((upload_id IS NULL) = (payload_proof IS NULL)),
    CHECK ((state='completed') = (target_version_id IS NOT NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS object_replication_repair_active_key_idx
    ON object_replication_repairs (policy_id,object_key) WHERE state IN ('pending','blocked');
CREATE INDEX IF NOT EXISTS object_replication_repair_due_idx
    ON object_replication_repairs (policy_id,available_at,id) WHERE state='pending';
CREATE INDEX IF NOT EXISTS object_replication_repair_recent_idx
    ON object_replication_repairs (policy_id,enqueued_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS object_replication_repair_finding_idx
    ON object_replication_repairs (audit_id,object_key);

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF to_regclass('object_replication_repairs') IS NOT NULL
        AND EXISTS (SELECT 1 FROM object_replication_repairs WHERE state IN ('pending','blocked')) THEN
        RAISE EXCEPTION 'cannot discard active replication repairs';
    END IF;
END $$;
DROP TABLE IF EXISTS object_replication_repairs;
-- +goose StatementEnd
