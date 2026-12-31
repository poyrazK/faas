-- filename: 20261231120532300_job_volumes.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys lock the tables they name briefly.
SET LOCAL lock_timeout = '5s';

-- ADR-20261228093500 §4: the named volumes a job attaches. A job writes one
-- at most.
CREATE TABLE IF NOT EXISTS job_volume_attachments (
 job_id uuid NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
 volume_id uuid NOT NULL REFERENCES sandbox_named_volumes(id) ON DELETE CASCADE,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 mode text NOT NULL CHECK (mode IN ('ro', 'rw')),
 -- NULL takes the newest stored version for each run.
 version_id uuid,
 mount_path text NOT NULL CHECK (char_length(mount_path) BETWEEN 2 AND 255 AND mount_path ~ '^/'),
 position smallint NOT NULL CHECK (position BETWEEN 0 AND 15),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (job_id, volume_id),
 UNIQUE (job_id, mount_path),
 CHECK (mode='ro' OR version_id IS NULL)
);
CREATE INDEX IF NOT EXISTS job_volume_attachments_volume ON job_volume_attachments (volume_id);
CREATE UNIQUE INDEX IF NOT EXISTS job_volume_attachments_writer ON job_volume_attachments (job_id) WHERE mode='rw';
COMMENT ON TABLE job_volume_attachments IS 'ADR-20261228093500 §4: named volumes a job attaches.';

-- The run that holds a volume's writer lease, beside writer_session_id. No
-- foreign key: a trigger on job_runs ends a lease with its run.
ALTER TABLE sandbox_named_volumes ADD COLUMN IF NOT EXISTS writer_job_run_id uuid;

-- +goose Down
ALTER TABLE sandbox_named_volumes DROP COLUMN IF EXISTS writer_job_run_id;
DROP TABLE IF EXISTS job_volume_attachments;
