-- filename: 20261219105149170_object_replication_source_audit_schedules.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS object_replication_source_audit_schedules (
    policy_id uuid PRIMARY KEY REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    interval_seconds integer NOT NULL CHECK (interval_seconds=0 OR interval_seconds BETWEEN 3600 AND 2592000),
    configured_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    lease_until timestamptz,
    CHECK ((lease_token IS NULL) = (lease_until IS NULL))
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS object_replication_source_audit_schedules;
