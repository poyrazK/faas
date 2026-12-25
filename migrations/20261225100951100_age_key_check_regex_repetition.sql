-- filename: 20261225100951100_age_key_check_regex_repetition.sql
-- migration-compat: expand
-- 20261223130903100 checks age key ids with `pq1[0-9a-z]{1,2041}`. Postgres
-- allows a repetition count of at most 255 and only notices when the check
-- runs, so every write of a key id to these 14 tables failed with "invalid
-- repetition count(s)", for classic keys too. The same rule without the count:
-- a classic recipient (62 characters) or `age1pq1…` up to 2048 characters.
-- Each check is added online under a new name and validated, then the broken
-- one dropped, each step committing on its own and guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployment_sidecar_env_reseals'::regclass AND conname = 'deployment_sidecar_env_reseals_kid_v2_chk') THEN
  ALTER TABLE deployment_sidecar_env_reseals ADD CONSTRAINT deployment_sidecar_env_reseals_kid_v2_chk
   CHECK (kid ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(kid) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE deployment_sidecar_env_reseals VALIDATE CONSTRAINT deployment_sidecar_env_reseals_kid_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE deployment_sidecar_env_reseals DROP CONSTRAINT IF EXISTS deployment_sidecar_env_reseals_kid_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_keys'::regclass AND conname = 'managed_postgres_live_keys_recipient_v2_chk') THEN
  ALTER TABLE managed_postgres_live_keys ADD CONSTRAINT managed_postgres_live_keys_recipient_v2_chk
   CHECK (recipient ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(recipient) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE managed_postgres_live_keys VALIDATE CONSTRAINT managed_postgres_live_keys_recipient_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE managed_postgres_live_keys DROP CONSTRAINT IF EXISTS managed_postgres_live_keys_recipient_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_live_logins'::regclass AND conname = 'managed_postgres_live_logins_recipient_v2_chk') THEN
  ALTER TABLE managed_postgres_live_logins ADD CONSTRAINT managed_postgres_live_logins_recipient_v2_chk
   CHECK (recipient ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(recipient) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE managed_postgres_live_logins VALIDATE CONSTRAINT managed_postgres_live_logins_recipient_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE managed_postgres_live_logins DROP CONSTRAINT IF EXISTS managed_postgres_live_logins_recipient_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_archives'::regclass AND conname = 'project_environment_clone_postgres_archives_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_archives ADD CONSTRAINT project_environment_clone_postgres_archives_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_archives VALIDATE CONSTRAINT project_environment_clone_postgres_archives_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_archives DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_archives_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_contents'::regclass AND conname = 'project_environment_clone_postgres_contents_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_contents ADD CONSTRAINT project_environment_clone_postgres_contents_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_contents VALIDATE CONSTRAINT project_environment_clone_postgres_contents_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_contents DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_contents_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_database_plans'::regclass AND conname = 'project_environment_clone_postgres_database_plans_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_database_plans ADD CONSTRAINT project_environment_clone_postgres_database_plans_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_database_plans VALIDATE CONSTRAINT project_environment_clone_postgres_database_plans_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_database_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_database_plans_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_database_sql_pins'::regclass AND conname = 'project_environment_clone_postgres_database_sql_p_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_database_sql_pins ADD CONSTRAINT project_environment_clone_postgres_database_sql_p_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_database_sql_pins VALIDATE CONSTRAINT project_environment_clone_postgres_database_sql_p_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_database_sql_pins DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_database_sql_pi_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_inventories'::regclass AND conname = 'project_environment_clone_postgres_inventories_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_inventories ADD CONSTRAINT project_environment_clone_postgres_inventories_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_inventories VALIDATE CONSTRAINT project_environment_clone_postgres_inventories_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_inventories DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_inventories_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_membership_plans'::regclass AND conname = 'project_environment_clone_postgres_membership_pla_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_membership_plans ADD CONSTRAINT project_environment_clone_postgres_membership_pla_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_membership_plans VALIDATE CONSTRAINT project_environment_clone_postgres_membership_pla_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_membership_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_membership_plan_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_role_plans'::regclass AND conname = 'project_environment_clone_postgres_role_plans_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_role_plans ADD CONSTRAINT project_environment_clone_postgres_role_plans_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_role_plans VALIDATE CONSTRAINT project_environment_clone_postgres_role_plans_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_role_plans DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_role_plans_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_target_sql_pins'::regclass AND conname = 'project_environment_clone_postgres_target_sql_pin_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_target_sql_pins ADD CONSTRAINT project_environment_clone_postgres_target_sql_pin_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_target_sql_pins VALIDATE CONSTRAINT project_environment_clone_postgres_target_sql_pin_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_target_sql_pins DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_target_sql_pins_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_verification_attempts'::regclass AND conname = 'project_environment_clone_postgres_verification_a_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_verification_attempts ADD CONSTRAINT project_environment_clone_postgres_verification_a_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_verification_attempts VALIDATE CONSTRAINT project_environment_clone_postgres_verification_a_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_verification_attempts DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_verification_at_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environment_clone_postgres_verifications'::regclass AND conname = 'project_environment_clone_postgres_verifications_key_id_v2_chk') THEN
  ALTER TABLE project_environment_clone_postgres_verifications ADD CONSTRAINT project_environment_clone_postgres_verifications_key_id_v2_chk
   CHECK (key_id ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(key_id) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_verifications VALIDATE CONSTRAINT project_environment_clone_postgres_verifications_key_id_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE project_environment_clone_postgres_verifications DROP CONSTRAINT IF EXISTS project_environment_clone_postgres_verifications_key_id_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $fix$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'release_secret_key_retirements'::regclass AND conname = 'release_secret_key_retirements_kid_v2_chk') THEN
  ALTER TABLE release_secret_key_retirements ADD CONSTRAINT release_secret_key_retirements_kid_v2_chk
   CHECK (kid ~ '^age1([0-9a-z]{58}|pq1[0-9a-z]+)$' AND octet_length(kid) <= 2048) NOT VALID;
 END IF;
END $fix$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE release_secret_key_retirements VALIDATE CONSTRAINT release_secret_key_retirements_kid_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE release_secret_key_retirements DROP CONSTRAINT IF EXISTS release_secret_key_retirements_kid_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $verify$
DECLARE left_over text;
BEGIN
 SELECT string_agg(conname, ', ') INTO left_over FROM pg_constraint
  WHERE contype = 'c' AND connamespace = current_schema()::regnamespace
    AND pg_get_constraintdef(oid) LIKE '%{1,2041}%';
 IF left_over IS NOT NULL THEN
  RAISE EXCEPTION 'broken age key checks remain: %', left_over;
 END IF;
END $verify$;
-- +goose StatementEnd

-- +goose Down
-- The checks this replaces reject every write, so they are not restored.
SELECT 1;
