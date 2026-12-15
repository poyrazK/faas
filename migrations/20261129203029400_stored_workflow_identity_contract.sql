-- filename: 20261129203029400_stored_workflow_identity_contract.sql
-- migration-compat: contract
-- ADR-20261104120000 amendment 2026-11-29: the primary keys of
-- stored_workflows and stored_workflow_revisions become (app_id, name,
-- environment_key) and (app_id, name, environment_key, version), attaching
-- the indexes 20261129203029200 built. (app_id, name) is no longer unique,
-- so a stage can reuse a production workflow name. Every writer since the
-- previous release targets the per-environment name index
-- (stored_workflows_app_environment_name_uniq, kept) and names its
-- revision's environment; nothing references the old keys any more
-- (20261129203029300). A stage reuses a name only once apid's runtime key
-- stage_workflow_name_reuse_enabled is on, after every apid and schedd
-- reads workflows per environment.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
                WHERE c.relname = 'stored_workflows_pkey' AND i.indnatts = 3) THEN
  ALTER TABLE stored_workflows DROP CONSTRAINT stored_workflows_pkey,
    ADD CONSTRAINT stored_workflows_pkey PRIMARY KEY USING INDEX stored_workflows_identity_key;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
                WHERE c.relname = 'stored_workflow_revisions_pkey' AND i.indnatts = 4) THEN
  ALTER TABLE stored_workflow_revisions DROP CONSTRAINT stored_workflow_revisions_pkey,
    ADD CONSTRAINT stored_workflow_revisions_pkey PRIMARY KEY USING INDEX stored_workflow_revisions_identity_key;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- A stage that reused a production name blocks this; delete or rename the
-- stage's workflow first. The identity indexes are rebuilt beside the keys
-- so the side tables' keys (20261129203029300) move onto them and Up can
-- attach them again.
SET lock_timeout = '5s';
SET statement_timeout = 0;
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stored_workflows_app_name_key ON stored_workflows (app_id, name);
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stored_workflow_revisions_app_name_version_key ON stored_workflow_revisions (app_id, name, version);
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stored_workflows_identity_key ON stored_workflows (app_id, name, environment_key);
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stored_workflow_revisions_identity_key ON stored_workflow_revisions (app_id, name, environment_key, version);
ALTER TABLE stored_workflow_live_suites DROP CONSTRAINT IF EXISTS stored_workflow_live_suites_workflow_fkey;
ALTER TABLE stored_workflow_live_verifications DROP CONSTRAINT IF EXISTS stored_workflow_live_verifications_workflow_fkey;
ALTER TABLE stored_workflow_live_baseline_promotions DROP CONSTRAINT IF EXISTS stored_workflow_live_baseline_promotions_workflow_fkey;
ALTER TABLE stored_workflow_live_baseline_retirements DROP CONSTRAINT IF EXISTS stored_workflow_live_baseline_retirements_workflow_fkey;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'stored_workflows_pkey' AND i.indnatts = 3) THEN
  ALTER TABLE stored_workflows DROP CONSTRAINT stored_workflows_pkey,
    ADD CONSTRAINT stored_workflows_pkey PRIMARY KEY USING INDEX stored_workflows_app_name_key;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'stored_workflow_revisions_pkey' AND i.indnatts = 4) THEN
  ALTER TABLE stored_workflow_revisions DROP CONSTRAINT stored_workflow_revisions_pkey,
    ADD CONSTRAINT stored_workflow_revisions_pkey PRIMARY KEY USING INDEX stored_workflow_revisions_app_name_version_key;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'stored_workflow_live_suites'::regclass AND conname = 'stored_workflow_live_suites_workflow_fkey') THEN
  ALTER TABLE stored_workflow_live_suites ADD CONSTRAINT stored_workflow_live_suites_workflow_fkey
    FOREIGN KEY (app_id, name, environment_key) REFERENCES stored_workflows(app_id, name, environment_key) ON DELETE CASCADE NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'stored_workflow_live_verifications'::regclass AND conname = 'stored_workflow_live_verifications_workflow_fkey') THEN
  ALTER TABLE stored_workflow_live_verifications ADD CONSTRAINT stored_workflow_live_verifications_workflow_fkey
    FOREIGN KEY (app_id, name, environment_key) REFERENCES stored_workflows(app_id, name, environment_key) ON DELETE CASCADE NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'stored_workflow_live_baseline_promotions'::regclass AND conname = 'stored_workflow_live_baseline_promotions_workflow_fkey') THEN
  ALTER TABLE stored_workflow_live_baseline_promotions ADD CONSTRAINT stored_workflow_live_baseline_promotions_workflow_fkey
    FOREIGN KEY (app_id, name, environment_key) REFERENCES stored_workflows(app_id, name, environment_key) ON DELETE CASCADE NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'stored_workflow_live_baseline_retirements'::regclass AND conname = 'stored_workflow_live_baseline_retirements_workflow_fkey') THEN
  ALTER TABLE stored_workflow_live_baseline_retirements ADD CONSTRAINT stored_workflow_live_baseline_retirements_workflow_fkey
    FOREIGN KEY (app_id, name, environment_key) REFERENCES stored_workflows(app_id, name, environment_key) ON DELETE CASCADE NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE stored_workflow_live_suites VALIDATE CONSTRAINT stored_workflow_live_suites_workflow_fkey;
ALTER TABLE stored_workflow_live_verifications VALIDATE CONSTRAINT stored_workflow_live_verifications_workflow_fkey;
ALTER TABLE stored_workflow_live_baseline_promotions VALIDATE CONSTRAINT stored_workflow_live_baseline_promotions_workflow_fkey;
ALTER TABLE stored_workflow_live_baseline_retirements VALIDATE CONSTRAINT stored_workflow_live_baseline_retirements_workflow_fkey;
