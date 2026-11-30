-- filename: 20261129203029100_stored_workflow_environment_key.sql
-- migration-compat: expand
-- ADR-20261104120000 amendment 2026-11-29: a stored workflow is identified
-- by (app_id, name, environment), so a stage can reuse a production
-- workflow name. environment_key is that environment as a plain column the
-- primary keys and foreign keys can name: the stage's id, or the zero UUID
-- for production. A trigger derives it from environment_id, so a release
-- that never writes it (N-1) still keeps it right. The constant default
-- adds the column without rewriting the table.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

ALTER TABLE stored_workflows ADD COLUMN IF NOT EXISTS environment_key uuid NOT NULL
  DEFAULT '00000000-0000-0000-0000-000000000000'::uuid;
ALTER TABLE stored_workflow_revisions ADD COLUMN IF NOT EXISTS environment_key uuid NOT NULL
  DEFAULT '00000000-0000-0000-0000-000000000000'::uuid;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION stored_workflow_environment_key() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
  NEW.environment_key := COALESCE(NEW.environment_id, '00000000-0000-0000-0000-000000000000'::uuid);
  RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS stored_workflows_environment_key ON stored_workflows;
CREATE TRIGGER stored_workflows_environment_key BEFORE INSERT OR UPDATE OF environment_id, environment_key ON stored_workflows
  FOR EACH ROW EXECUTE FUNCTION stored_workflow_environment_key();
-- Revisions take environment_id from their workflow (an earlier trigger,
-- stored_workflow_revision_environment); this one runs after it by name.
DROP TRIGGER IF EXISTS stored_workflow_revisions_environment_key ON stored_workflow_revisions;
CREATE TRIGGER stored_workflow_revisions_environment_key BEFORE INSERT OR UPDATE OF environment_id, environment_key ON stored_workflow_revisions
  FOR EACH ROW EXECUTE FUNCTION stored_workflow_environment_key();

-- Stage rows written before the column: batches of 1,000, each committed.
-- +goose StatementBegin
DO $$
DECLARE batch_size integer;
BEGIN
  LOOP
    UPDATE stored_workflows SET environment_key = environment_id
     WHERE (app_id, name) IN (SELECT app_id, name FROM stored_workflows
       WHERE environment_id IS NOT NULL AND environment_key <> environment_id
       ORDER BY app_id, name LIMIT 1000);
    GET DIAGNOSTICS batch_size = ROW_COUNT;
    COMMIT;
    EXIT WHEN batch_size = 0;
  END LOOP;
  LOOP
    UPDATE stored_workflow_revisions SET environment_key = environment_id
     WHERE (app_id, name, version) IN (SELECT app_id, name, version FROM stored_workflow_revisions
       WHERE environment_id IS NOT NULL AND environment_key <> environment_id
       ORDER BY app_id, name, version LIMIT 1000);
    GET DIAGNOSTICS batch_size = ROW_COUNT;
    COMMIT;
    EXIT WHEN batch_size = 0;
  END LOOP;
END;
$$;
-- +goose StatementEnd

-- The production-only side tables of a workflow (live suites, verifications,
-- baseline promotions and retirements) name production's environment key.
ALTER TABLE stored_workflow_live_suites ADD COLUMN IF NOT EXISTS environment_key uuid NOT NULL
  DEFAULT '00000000-0000-0000-0000-000000000000'::uuid;
ALTER TABLE stored_workflow_live_verifications ADD COLUMN IF NOT EXISTS environment_key uuid NOT NULL
  DEFAULT '00000000-0000-0000-0000-000000000000'::uuid;
ALTER TABLE stored_workflow_live_baseline_promotions ADD COLUMN IF NOT EXISTS environment_key uuid NOT NULL
  DEFAULT '00000000-0000-0000-0000-000000000000'::uuid;
ALTER TABLE stored_workflow_live_baseline_retirements ADD COLUMN IF NOT EXISTS environment_key uuid NOT NULL
  DEFAULT '00000000-0000-0000-0000-000000000000'::uuid;

-- +goose Down
SET lock_timeout = '5s';
ALTER TABLE stored_workflow_live_baseline_retirements DROP COLUMN IF EXISTS environment_key;
ALTER TABLE stored_workflow_live_baseline_promotions DROP COLUMN IF EXISTS environment_key;
ALTER TABLE stored_workflow_live_verifications DROP COLUMN IF EXISTS environment_key;
ALTER TABLE stored_workflow_live_suites DROP COLUMN IF EXISTS environment_key;
DROP TRIGGER IF EXISTS stored_workflow_revisions_environment_key ON stored_workflow_revisions;
DROP TRIGGER IF EXISTS stored_workflows_environment_key ON stored_workflows;
DROP FUNCTION IF EXISTS stored_workflow_environment_key();
ALTER TABLE stored_workflow_revisions DROP COLUMN IF EXISTS environment_key;
ALTER TABLE stored_workflows DROP COLUMN IF EXISTS environment_key;
