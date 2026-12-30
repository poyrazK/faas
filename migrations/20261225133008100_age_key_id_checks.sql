-- migration-compat: expand
-- 20261223130903100 gave 14 key-id CHECKs the pattern pq1[0-9a-z]{1,2041}.
-- Postgres allows a repeat count up to 255 and reads the pattern only when it
-- checks a row, so the migration passed on empty tables and every later write
-- to them failed with "invalid repetition count(s)". The same rule with
-- length() for the 2048-character cap (ADR-20261203090749 slice 2) goes in
-- under a new name, and the broken CHECK goes away. Re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $k1$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployment_sidecar_env_reseals'::regclass AND conname = 'deployment_sidecar_env_reseals_kid_chk2') THEN
    ALTER TABLE deployment_sidecar_env_reseals ADD CONSTRAINT deployment_sidecar_env_reseals_kid_chk2
      CHECK (kid ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(kid) <= 2048) NOT VALID;
  END IF;
END
$k1$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k2$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_keys'::regclass AND conname = 'managed_postgres_live_keys_recipient_chk2') THEN
    ALTER TABLE managed_postgres_live_keys ADD CONSTRAINT managed_postgres_live_keys_recipient_chk2
      CHECK (recipient ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(recipient) <= 2048) NOT VALID;
  END IF;
END
$k2$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k3$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_logins'::regclass AND conname = 'managed_postgres_live_logins_recipient_chk2') THEN
    ALTER TABLE managed_postgres_live_logins ADD CONSTRAINT managed_postgres_live_logins_recipient_chk2
      CHECK (recipient ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(recipient) <= 2048) NOT VALID;
  END IF;
END
$k3$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k4$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_archives'::regclass AND conname = 'project_environment_clone_postgres_archives_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_archives ADD CONSTRAINT project_environment_clone_postgres_archives_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k4$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k5$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_contents'::regclass AND conname = 'project_environment_clone_postgres_contents_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_contents ADD CONSTRAINT project_environment_clone_postgres_contents_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k5$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k6$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_database_plans'::regclass AND conname = 'project_environment_clone_postgres_database_plans_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_database_plans ADD CONSTRAINT project_environment_clone_postgres_database_plans_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k6$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k7$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_database_sql_pins'::regclass AND conname = 'project_environment_clone_postgres_database_sql_pi_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_database_sql_pins ADD CONSTRAINT project_environment_clone_postgres_database_sql_pi_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k7$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k8$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_inventories'::regclass AND conname = 'project_environment_clone_postgres_inventories_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_inventories ADD CONSTRAINT project_environment_clone_postgres_inventories_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k8$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k9$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_membership_plans'::regclass AND conname = 'project_environment_clone_postgres_membership_plan_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_membership_plans ADD CONSTRAINT project_environment_clone_postgres_membership_plan_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k9$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k10$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_role_plans'::regclass AND conname = 'project_environment_clone_postgres_role_plans_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_role_plans ADD CONSTRAINT project_environment_clone_postgres_role_plans_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k10$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k11$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_target_sql_pins'::regclass AND conname = 'project_environment_clone_postgres_target_sql_pins_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_target_sql_pins ADD CONSTRAINT project_environment_clone_postgres_target_sql_pins_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k11$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k12$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_verification_attempts'::regclass AND conname = 'project_environment_clone_postgres_verification_at_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_verification_attempts ADD CONSTRAINT project_environment_clone_postgres_verification_at_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k12$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k13$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_verifications'::regclass AND conname = 'project_environment_clone_postgres_verifications_key_id_chk2') THEN
    ALTER TABLE project_environment_clone_postgres_verifications ADD CONSTRAINT project_environment_clone_postgres_verifications_key_id_chk2
      CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(key_id) <= 2048) NOT VALID;
  END IF;
END
$k13$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $k14$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'release_secret_key_retirements'::regclass AND conname = 'release_secret_key_retirements_kid_chk2') THEN
    ALTER TABLE release_secret_key_retirements ADD CONSTRAINT release_secret_key_retirements_kid_chk2
      CHECK (kid ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND length(kid) <= 2048) NOT VALID;
  END IF;
END
$k14$;
-- +goose StatementEnd

ALTER TABLE deployment_sidecar_env_reseals VALIDATE CONSTRAINT deployment_sidecar_env_reseals_kid_chk2;
ALTER TABLE managed_postgres_live_keys VALIDATE CONSTRAINT managed_postgres_live_keys_recipient_chk2;
ALTER TABLE managed_postgres_live_logins VALIDATE CONSTRAINT managed_postgres_live_logins_recipient_chk2;
ALTER TABLE project_environment_clone_postgres_archives VALIDATE CONSTRAINT project_environment_clone_postgres_archives_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_contents VALIDATE CONSTRAINT project_environment_clone_postgres_contents_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_database_plans VALIDATE CONSTRAINT project_environment_clone_postgres_database_plans_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_database_sql_pins VALIDATE CONSTRAINT project_environment_clone_postgres_database_sql_pi_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_inventories VALIDATE CONSTRAINT project_environment_clone_postgres_inventories_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_membership_plans VALIDATE CONSTRAINT project_environment_clone_postgres_membership_plan_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_role_plans VALIDATE CONSTRAINT project_environment_clone_postgres_role_plans_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_target_sql_pins VALIDATE CONSTRAINT project_environment_clone_postgres_target_sql_pins_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_verification_attempts VALIDATE CONSTRAINT project_environment_clone_postgres_verification_at_key_id_chk2;
ALTER TABLE project_environment_clone_postgres_verifications VALIDATE CONSTRAINT project_environment_clone_postgres_verifications_key_id_chk2;
ALTER TABLE release_secret_key_retirements VALIDATE CONSTRAINT release_secret_key_retirements_kid_chk2;

ALTER TABLE deployment_sidecar_env_reseals DROP CONSTRAINT IF EXISTS deployment_sidecar_env_reseals_kid_check;
ALTER TABLE managed_postgres_live_keys DROP CONSTRAINT IF EXISTS managed_postgres_live_keys_recipient_check;
ALTER TABLE managed_postgres_live_logins DROP CONSTRAINT IF EXISTS managed_postgres_live_logins_recipient_check;
ALTER TABLE project_environment_clone_postgres_archives DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_archives_key_id_check;
ALTER TABLE project_environment_clone_postgres_contents DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_contents_key_id_check;
ALTER TABLE project_environment_clone_postgres_database_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_database_plans_key_id_check;
ALTER TABLE project_environment_clone_postgres_database_sql_pins DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_database_sql_pi_key_id_check;
ALTER TABLE project_environment_clone_postgres_inventories DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_inventories_key_id_check;
ALTER TABLE project_environment_clone_postgres_membership_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_membership_plan_key_id_check;
ALTER TABLE project_environment_clone_postgres_role_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_role_plans_key_id_check;
ALTER TABLE project_environment_clone_postgres_target_sql_pins DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_target_sql_pins_key_id_check;
ALTER TABLE project_environment_clone_postgres_verification_attempts DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_verification_at_key_id_check;
ALTER TABLE project_environment_clone_postgres_verifications DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_verifications_key_id_check;
ALTER TABLE release_secret_key_retirements DROP CONSTRAINT IF EXISTS release_secret_key_retirements_kid_check;
RESET lock_timeout;

-- +goose Down
-- The replaced CHECKs refused every write, so there is nothing to restore.
SELECT 1;
