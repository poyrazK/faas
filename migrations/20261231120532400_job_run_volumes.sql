-- filename: 20261231120532400_job_run_volumes.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys lock the tables they name briefly.
SET LOCAL lock_timeout = '5s';

-- What a run got: the versions it reads, fixed as it was created, or the one
-- its current attempt writes over. publishing_instance_id is the attempt whose
-- output is being stored, with the output manifest it exited with.
CREATE TABLE IF NOT EXISTS job_run_volume_attachments (
 run_id uuid NOT NULL REFERENCES job_runs(id) ON DELETE CASCADE,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 mode text NOT NULL CHECK (mode IN ('ro', 'rw')),
 version_id uuid,
 mount_path text NOT NULL CHECK (char_length(mount_path) BETWEEN 2 AND 255 AND mount_path ~ '^/'),
 position smallint NOT NULL CHECK (position BETWEEN 0 AND 15),
 publishing_instance_id uuid,
 output_manifest jsonb,
 published_version_id uuid,
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (run_id, volume_id),
 UNIQUE (run_id, mount_path),
 CHECK (mode='rw' OR version_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS job_run_volume_attachments_version ON job_run_volume_attachments (version_id);
CREATE INDEX IF NOT EXISTS job_run_volume_attachments_volume ON job_run_volume_attachments (volume_id);
CREATE INDEX IF NOT EXISTS job_run_volume_attachments_publishing ON job_run_volume_attachments (run_id) WHERE publishing_instance_id IS NOT NULL;
COMMENT ON TABLE job_run_volume_attachments IS 'ADR-20261228093500 §4: the volume versions a job run reads or writes over.';

-- The run that wrote a version. No foreign key: the version outlives the run.
ALTER TABLE sandbox_named_volume_versions ADD COLUMN IF NOT EXISTS job_run_id uuid;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION resolve_job_run_volumes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 a record;
 resolved uuid;
BEGIN
 FOR a IN SELECT x.volume_id, x.mode, x.mount_path, x.position, x.account_id, v.name, coalesce(x.version_id, v.latest_version_id) AS version_id
            FROM job_volume_attachments x JOIN sandbox_named_volumes v ON v.id=x.volume_id
           WHERE x.job_id=NEW.job_id ORDER BY x.position LOOP
  resolved := NULL;
  IF a.mode='rw' THEN
   IF NEW.tasks > 1 THEN
    RAISE EXCEPTION 'a run that writes volume % has one task', a.name
     USING ERRCODE='check_violation', CONSTRAINT='job_volume_writer_tasks', DETAIL=a.name;
   END IF;
  ELSE
   SELECT r.id INTO resolved FROM sandbox_named_volume_versions r
    WHERE r.id=a.version_id AND r.volume_id=a.volume_id AND r.account_id=a.account_id AND r.state='stored' FOR SHARE;
   IF resolved IS NULL THEN
    RAISE EXCEPTION 'volume % has no stored version to run with', a.name
     USING ERRCODE='check_violation', CONSTRAINT='job_volume_version_missing', DETAIL=a.name;
   END IF;
  END IF;
  INSERT INTO job_run_volume_attachments (run_id, volume_id, account_id, mode, version_id, mount_path, position)
   VALUES (NEW.id, a.volume_id, a.account_id, a.mode, resolved, a.mount_path, a.position);
 END LOOP;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER job_run_resolve_volumes AFTER INSERT ON job_runs FOR EACH ROW EXECUTE FUNCTION resolve_job_run_volumes();

-- However a run ends, its writer lease ends with it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION release_job_run_volumes() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE sandbox_named_volumes v SET writer_job_run_id=NULL, updated_at=now()
  FROM job_run_volume_attachments a
  WHERE a.run_id=OLD.id AND a.mode='rw' AND v.id=a.volume_id AND v.writer_job_run_id=OLD.id;
 IF TG_OP='DELETE' THEN
  RETURN OLD;
 END IF;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER job_run_release_volumes AFTER UPDATE OF aggregate_status ON job_runs FOR EACH ROW
 WHEN (NEW.aggregate_status NOT IN ('queued', 'running') AND OLD.aggregate_status IS DISTINCT FROM NEW.aggregate_status)
 EXECUTE FUNCTION release_job_run_volumes();
CREATE OR REPLACE TRIGGER job_run_delete_volumes BEFORE DELETE ON job_runs FOR EACH ROW EXECUTE FUNCTION release_job_run_volumes();

-- +goose Down
DROP TRIGGER IF EXISTS job_run_delete_volumes ON job_runs;
DROP TRIGGER IF EXISTS job_run_release_volumes ON job_runs;
DROP FUNCTION IF EXISTS release_job_run_volumes();
DROP TRIGGER IF EXISTS job_run_resolve_volumes ON job_runs;
DROP FUNCTION IF EXISTS resolve_job_run_volumes();
ALTER TABLE sandbox_named_volume_versions DROP COLUMN IF EXISTS job_run_id;
DROP TABLE IF EXISTS job_run_volume_attachments;
