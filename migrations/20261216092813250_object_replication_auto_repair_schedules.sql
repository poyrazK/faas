-- filename: 20261216092813250_object_replication_auto_repair_schedules.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE object_replication_repairs ADD COLUMN IF NOT EXISTS automatic boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS object_replication_auto_repair_schedules (
    policy_id uuid PRIMARY KEY REFERENCES object_replication_policies(id) ON DELETE CASCADE,
    enabled boolean NOT NULL DEFAULT false,
    batch_limit integer NOT NULL CHECK (batch_limit BETWEEN 1 AND 100),
    batch_bytes bigint NOT NULL CHECK (batch_bytes > 0),
    hourly_limit integer NOT NULL CHECK (hourly_limit BETWEEN 1 AND 1000),
    recent_admissions timestamptz[] NOT NULL DEFAULT '{}' CHECK (cardinality(recent_admissions) <= 1000),
    scrub_id uuid,
    cursor text NOT NULL DEFAULT '',
    outcomes jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(outcomes)='object'),
    reserved_read_bytes bigint NOT NULL DEFAULT 0 CHECK (reserved_read_bytes >= 0),
    next_read_bytes bigint NOT NULL DEFAULT 0 CHECK (next_read_bytes >= 0),
    next_batch_at timestamptz NOT NULL DEFAULT now(),
    next_admission_at timestamptz,
    completed_at timestamptz,
    last_batch_failed boolean NOT NULL DEFAULT false,
    lease_token uuid,
    lease_until timestamptz,
    CHECK ((lease_token IS NULL)=(lease_until IS NULL))
);

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_replication_repairs WHERE automatic)
        OR EXISTS (SELECT 1 FROM object_replication_auto_repair_schedules WHERE enabled OR cardinality(recent_admissions)>0) THEN
        RAISE EXCEPTION 'cannot discard automatic repair policy or admission history';
    END IF;
END $$;
DROP TABLE IF EXISTS object_replication_auto_repair_schedules;
ALTER TABLE object_replication_repairs DROP COLUMN IF EXISTS automatic;
-- +goose StatementEnd
