-- filename: 20261129203029300_stored_workflow_side_table_keys.sql
-- migration-compat: expand
-- ADR-20261104120000 amendment 2026-11-29: a workflow's live suites,
-- verifications and baseline promotions and retirements reference it by
-- (app_id, name, environment_key) instead of (app_id, name), so the
-- (app_id, name) key can go. Each new key is added NOT VALID under a new
-- name, validated, and only then is the old one dropped; every statement
-- is its own transaction and every step is re-runnable. The side tables
-- stay production's: their environment_key is the zero UUID.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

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

ALTER TABLE stored_workflow_live_suites DROP CONSTRAINT IF EXISTS stored_workflow_live_suites_app_id_name_fkey;
ALTER TABLE stored_workflow_live_verifications DROP CONSTRAINT IF EXISTS stored_workflow_live_verifications_app_id_name_fkey;
ALTER TABLE stored_workflow_live_baseline_promotions DROP CONSTRAINT IF EXISTS stored_workflow_live_baseline_promotions_app_id_name_fkey;
ALTER TABLE stored_workflow_live_baseline_retirements DROP CONSTRAINT IF EXISTS stored_workflow_live_baseline_retirements_app_id_name_fkey;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'stored_workflow_live_suites'::regclass AND conname = 'stored_workflow_live_suites_app_id_name_fkey') THEN
  ALTER TABLE stored_workflow_live_suites ADD CONSTRAINT stored_workflow_live_suites_app_id_name_fkey
    FOREIGN KEY (app_id, name) REFERENCES stored_workflows(app_id, name) ON DELETE CASCADE NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'stored_workflow_live_verifications'::regclass AND conname = 'stored_workflow_live_verifications_app_id_name_fkey') THEN
  ALTER TABLE stored_workflow_live_verifications ADD CONSTRAINT stored_workflow_live_verifications_app_id_name_fkey
    FOREIGN KEY (app_id, name) REFERENCES stored_workflows(app_id, name) ON DELETE CASCADE NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'stored_workflow_live_baseline_promotions'::regclass AND conname = 'stored_workflow_live_baseline_promotions_app_id_name_fkey') THEN
  ALTER TABLE stored_workflow_live_baseline_promotions ADD CONSTRAINT stored_workflow_live_baseline_promotions_app_id_name_fkey
    FOREIGN KEY (app_id, name) REFERENCES stored_workflows(app_id, name) ON DELETE CASCADE NOT VALID;
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'stored_workflow_live_baseline_retirements'::regclass AND conname = 'stored_workflow_live_baseline_retirements_app_id_name_fkey') THEN
  ALTER TABLE stored_workflow_live_baseline_retirements ADD CONSTRAINT stored_workflow_live_baseline_retirements_app_id_name_fkey
    FOREIGN KEY (app_id, name) REFERENCES stored_workflows(app_id, name) ON DELETE CASCADE NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE stored_workflow_live_suites DROP CONSTRAINT IF EXISTS stored_workflow_live_suites_workflow_fkey;
ALTER TABLE stored_workflow_live_verifications DROP CONSTRAINT IF EXISTS stored_workflow_live_verifications_workflow_fkey;
ALTER TABLE stored_workflow_live_baseline_promotions DROP CONSTRAINT IF EXISTS stored_workflow_live_baseline_promotions_workflow_fkey;
ALTER TABLE stored_workflow_live_baseline_retirements DROP CONSTRAINT IF EXISTS stored_workflow_live_baseline_retirements_workflow_fkey;
