-- filename: 20261219105149240_object_replication_repair_preview_schedules.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS object_replication_repair_preview_schedules (
    policy_id uuid PRIMARY KEY REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    enabled boolean NOT NULL DEFAULT true,
    batch_limit integer NOT NULL CHECK (batch_limit BETWEEN 1 AND 100),
    batch_bytes bigint NOT NULL CHECK (batch_bytes > 0),
    scrub_id uuid,
    cursor text NOT NULL DEFAULT '',
    outcomes jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(outcomes)='object'),
    reserved_read_bytes bigint NOT NULL DEFAULT 0 CHECK (reserved_read_bytes >= 0),
    next_read_bytes bigint NOT NULL DEFAULT 0 CHECK (next_read_bytes >= 0),
    next_batch_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    last_batch_failed boolean NOT NULL DEFAULT false,
    lease_token uuid,
    lease_until timestamptz,
    CHECK ((lease_token IS NULL)=(lease_until IS NULL))
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS object_replication_repair_preview_schedules;
