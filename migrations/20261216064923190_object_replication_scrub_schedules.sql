-- filename: 20261216064923190_object_replication_scrub_schedules.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS object_replication_scrub_schedules (
    policy_id uuid PRIMARY KEY REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    interval_seconds integer NOT NULL CHECK (interval_seconds=0 OR interval_seconds BETWEEN 3600 AND 2592000),
    batch_bytes bigint NOT NULL CHECK (batch_bytes > 0),
    configured_at timestamptz NOT NULL DEFAULT now(),
    next_batch_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE object_replication_scrubs
    ADD COLUMN IF NOT EXISTS next_read_bytes bigint NOT NULL DEFAULT 0;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_scrubs DROP COLUMN IF EXISTS next_read_bytes;
DROP TABLE IF EXISTS object_replication_scrub_schedules;
