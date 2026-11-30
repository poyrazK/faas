-- filename: 20261130130012100_instance_resource_minutes_awake_reason.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261107122928 amendment 9: why the idle ladder saw the instance awake
-- for most of the minute (requests, cpu, net, pausable, not_paused). Empty
-- when vmmd did not measure it: older vmmd, ladder off, or a workload it
-- never pauses.
ALTER TABLE instance_resource_minutes ADD COLUMN IF NOT EXISTS awake_reason text NOT NULL DEFAULT '';
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'instance_resource_minutes_awake_reason_check' AND conrelid = 'instance_resource_minutes'::regclass) THEN
        ALTER TABLE instance_resource_minutes ADD CONSTRAINT instance_resource_minutes_awake_reason_check
            CHECK (awake_reason IN ('', 'requests', 'cpu', 'net', 'pausable', 'not_paused')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE instance_resource_minutes DROP CONSTRAINT IF EXISTS instance_resource_minutes_awake_reason_check;
ALTER TABLE instance_resource_minutes DROP COLUMN IF EXISTS awake_reason;
-- +goose StatementEnd
