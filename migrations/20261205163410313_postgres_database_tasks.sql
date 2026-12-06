-- filename: 20261205163410313_postgres_database_tasks.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261204214006: SQL on a managed database that no app is bound to runs
-- as a database task, in a task VM that belongs to the database. apid records
-- the admitted request; schedd owns the status from 'queued' on. The script
-- is never stored, only its SHA-256 and size, and the attach token only as
-- its SHA-256.
CREATE TABLE IF NOT EXISTS postgres_database_tasks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    mode text NOT NULL,
    script_sha256 bytea NOT NULL,
    script_bytes integer NOT NULL,
    max_rows integer NOT NULL,
    timeout_seconds integer NOT NULL,
    attach_token_sha256 bytea NOT NULL,
    status text NOT NULL DEFAULT 'queued',
    lease_token uuid,
    lease_owner text,
    lease_expires_at timestamptz,
    cancel_requested_at timestamptz,
    exit_code integer,
    failure_code text,
    failure_message text,
    started_at timestamptz,
    finished_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CONSTRAINT postgres_database_tasks_mode_chk CHECK (mode IN ('read', 'write')),
    CONSTRAINT postgres_database_tasks_script_chk CHECK (
        octet_length(script_sha256) = 32 AND script_bytes BETWEEN 1 AND 1048576
    ),
    CONSTRAINT postgres_database_tasks_max_rows_chk CHECK (max_rows BETWEEN 1 AND 10000),
    CONSTRAINT postgres_database_tasks_timeout_chk CHECK (timeout_seconds BETWEEN 1 AND 1800),
    CONSTRAINT postgres_database_tasks_attach_token_chk CHECK (octet_length(attach_token_sha256) = 32),
    CONSTRAINT postgres_database_tasks_status_chk CHECK (
        status IN ('queued', 'starting', 'running', 'succeeded', 'failed', 'timed_out', 'cancelled')
    ),
    CONSTRAINT postgres_database_tasks_lease_shape_chk CHECK (
        (lease_token IS NULL AND lease_owner IS NULL AND lease_expires_at IS NULL)
        OR
        (lease_token IS NOT NULL AND lease_owner IS NOT NULL AND lease_expires_at IS NOT NULL)
    ),
    CONSTRAINT postgres_database_tasks_lease_status_chk CHECK (
        (status IN ('starting', 'running')) = (lease_token IS NOT NULL)
    ),
    CONSTRAINT postgres_database_tasks_exit_code_chk CHECK (exit_code IS NULL OR exit_code BETWEEN 0 AND 255),
    CONSTRAINT postgres_database_tasks_failure_shape_chk CHECK (
        (failure_code IS NULL) = (failure_message IS NULL)
        AND (failure_code IS NULL OR status IN ('failed', 'timed_out'))
        AND (failure_code IS NULL OR octet_length(failure_code) BETWEEN 1 AND 64)
        AND (failure_message IS NULL OR octet_length(failure_message) <= 4096)
    ),
    CONSTRAINT postgres_database_tasks_timestamps_chk CHECK (
        (status = 'queued' AND started_at IS NULL AND finished_at IS NULL)
        OR (status IN ('starting', 'running') AND finished_at IS NULL)
        OR (status IN ('succeeded', 'failed', 'timed_out', 'cancelled') AND finished_at IS NOT NULL)
    )
);

-- One database task per database at a time (ADR-20261204214006 §7): a second
-- request fails on this index and apid answers 409.
CREATE UNIQUE INDEX IF NOT EXISTS postgres_database_tasks_one_active_idx
    ON postgres_database_tasks (database_id)
    WHERE status IN ('queued', 'starting', 'running');

CREATE INDEX IF NOT EXISTS postgres_database_tasks_queue_idx
    ON postgres_database_tasks (created_at, id)
    WHERE status = 'queued';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS postgres_database_tasks;
