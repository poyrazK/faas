-- filename: 20261211191702100_job_prefix_runs.sql
-- Jobs over a bucket prefix (ADR-20261211103408): a job's stored prefix, the
-- listings that turn a prefix into a run, the objects each run selected, and
-- run-scoped workload credentials for job tasks.
-- migration-compat: expand
-- migration-lint: allow index-build object_storage_workload_credentials: rows live at most 30 minutes and are swept every 5, so the table holds one row per live credential (hundreds), and the build is instant

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- A job's stored prefix. Runs that name no inputs use it; cron runs always do.
CREATE TABLE IF NOT EXISTS job_input_prefixes (
    job_id uuid PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    spec jsonb NOT NULL CHECK (jsonb_typeof(spec) = 'object' AND octet_length(spec::text) <= 16384),
    incremental boolean NOT NULL DEFAULT false,
    checkpoint_reset_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE job_input_prefixes IS 'A job''s stored bucket prefix (ADR-20261211103408); written by apid.';

-- One listing per prefix run. run_id is reserved when the run is requested;
-- the job_runs row with that id exists only once listing finished.
CREATE TABLE IF NOT EXISTS job_prefix_listings (
    run_id uuid PRIMARY KEY,
    job_id uuid NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    account_id uuid NOT NULL,
    trigger_kind text NOT NULL CHECK (trigger_kind IN ('manual', 'scheduled')),
    spec jsonb NOT NULL CHECK (jsonb_typeof(spec) = 'object' AND octet_length(spec::text) <= 16384),
    run_request jsonb NOT NULL CHECK (jsonb_typeof(run_request) = 'object' AND octet_length(run_request::text) <= 262144),
    status text NOT NULL DEFAULT 'listing' CHECK (status IN ('listing', 'listed', 'empty', 'failed', 'cancelled')),
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0 AND attempts <= 1000),
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    lease_token uuid,
    lease_expires_at timestamptz,
    listed_count integer NOT NULL DEFAULT 0 CHECK (listed_count >= 0),
    selected_count integer NOT NULL DEFAULT 0 CHECK (selected_count >= 0 AND selected_count <= 1000000),
    skipped_existing integer NOT NULL DEFAULT 0 CHECK (skipped_existing >= 0),
    tasks integer NOT NULL DEFAULT 0 CHECK (tasks >= 0 AND tasks <= 100000),
    listing_started_at timestamptz,
    listed_at timestamptz,
    bucket_name text CHECK (bucket_name IS NULL OR octet_length(bucket_name) BETWEEN 1 AND 255),
    endpoint text CHECK (endpoint IS NULL OR octet_length(endpoint) BETWEEN 1 AND 2048),
    region text CHECK (region IS NULL OR octet_length(region) BETWEEN 1 AND 128),
    versioned boolean NOT NULL DEFAULT false,
    error_code text CHECK (error_code IS NULL OR error_code ~ '^[a-z][a-z0-9_]{0,63}$'),
    error_detail text CHECK (error_detail IS NULL OR octet_length(error_detail) <= 2048),
    created_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    CHECK ((lease_token IS NULL) = (lease_expires_at IS NULL)),
    CHECK ((status = 'listing') = (finished_at IS NULL)),
    CHECK (status <> 'failed' OR error_code IS NOT NULL),
    CHECK (status NOT IN ('listed', 'empty') OR listed_at IS NOT NULL)
);
COMMENT ON TABLE job_prefix_listings IS 'Prefix runs being listed or listed (ADR-20261211103408); written by apid (all) and schedd (cron inserts).';
CREATE INDEX IF NOT EXISTS job_prefix_listings_due_idx
    ON job_prefix_listings (next_attempt_at) WHERE status = 'listing';
CREATE INDEX IF NOT EXISTS job_prefix_listings_job_idx
    ON job_prefix_listings (job_id, created_at DESC);

-- The objects a prefix run selected, in key order.
CREATE TABLE IF NOT EXISTS job_run_objects (
    run_id uuid NOT NULL REFERENCES job_prefix_listings(run_id) ON DELETE CASCADE,
    ordinal integer NOT NULL CHECK (ordinal >= 0 AND ordinal < 1000000),
    task_index integer NOT NULL CHECK (task_index >= 0 AND task_index < 100000),
    key text NOT NULL CHECK (octet_length(key) BETWEEN 1 AND 1024),
    version_id text CHECK (version_id IS NULL OR octet_length(version_id) BETWEEN 1 AND 1024),
    size bigint NOT NULL CHECK (size >= 0),
    etag text CHECK (etag IS NULL OR octet_length(etag) <= 256),
    last_modified timestamptz,
    PRIMARY KEY (run_id, ordinal)
);
COMMENT ON TABLE job_run_objects IS 'Objects selected by a prefix run (ADR-20261211103408); written by apid, read by apid and schedd.';
CREATE INDEX IF NOT EXISTS job_run_objects_task_idx ON job_run_objects (run_id, task_index, ordinal);

-- Run-scoped workload credentials: a job task instead of an app instance.
ALTER TABLE object_storage_workload_credentials ALTER COLUMN caller_app_id DROP NOT NULL;
ALTER TABLE object_storage_workload_credentials
    ADD COLUMN IF NOT EXISTS job_run_id uuid,
    ADD COLUMN IF NOT EXISTS task_index integer,
    ADD COLUMN IF NOT EXISTS write_key_prefix text;
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'object_storage_workload_credentials'::regclass
                   AND conname = 'object_storage_workload_credentials_job_scope_check') THEN
        ALTER TABLE object_storage_workload_credentials
            ADD CONSTRAINT object_storage_workload_credentials_job_scope_check CHECK (
                (task_index IS NULL OR task_index >= 0)
                AND (write_key_prefix IS NULL OR (octet_length(write_key_prefix) BETWEEN 1 AND 512 AND left(write_key_prefix, 1) <> '/'))
            ) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'object_storage_workload_credentials'::regclass
                   AND conname = 'object_storage_workload_credentials_caller_check') THEN
        ALTER TABLE object_storage_workload_credentials
            ADD CONSTRAINT object_storage_workload_credentials_caller_check CHECK (
                (caller_app_id IS NOT NULL AND job_run_id IS NULL AND task_index IS NULL AND write_key_prefix IS NULL)
                OR (caller_app_id IS NULL AND job_run_id IS NOT NULL AND task_index IS NOT NULL AND binding_id IS NULL)
            ) NOT VALID;
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS object_storage_workload_credentials_job_idx
    ON object_storage_workload_credentials (job_run_id, task_index) WHERE job_run_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP INDEX IF EXISTS object_storage_workload_credentials_job_idx;
ALTER TABLE object_storage_workload_credentials DROP CONSTRAINT IF EXISTS object_storage_workload_credentials_caller_check;
ALTER TABLE object_storage_workload_credentials DROP CONSTRAINT IF EXISTS object_storage_workload_credentials_job_scope_check;
DELETE FROM object_storage_workload_credentials WHERE caller_app_id IS NULL;
ALTER TABLE object_storage_workload_credentials
    DROP COLUMN IF EXISTS write_key_prefix,
    DROP COLUMN IF EXISTS task_index,
    DROP COLUMN IF EXISTS job_run_id;
ALTER TABLE object_storage_workload_credentials ALTER COLUMN caller_app_id SET NOT NULL;
DROP TABLE IF EXISTS job_run_objects;
DROP TABLE IF EXISTS job_prefix_listings;
DROP TABLE IF EXISTS job_input_prefixes;
-- +goose StatementEnd
