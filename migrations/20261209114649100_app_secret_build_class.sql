-- filename: 20261209114649100_app_secret_build_class.sql
-- migration-compat: expand
-- Build-only secrets (ADR-20261209114649): secret_class gains 'build', a secret
-- builds read and no workload receives. Keep the checks aligned with
-- api.ValidSecretClass. Each widened check replaces the old one online under a
-- new name: added NOT VALID, validated, then the old one dropped, each step
-- committing on its own and guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_secrets'::regclass AND conname = 'app_secrets_secret_class_v2_chk') THEN
  ALTER TABLE app_secrets ADD CONSTRAINT app_secrets_secret_class_v2_chk
    CHECK (secret_class IN ('persistent', 'ephemeral', 'build')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_secrets VALIDATE CONSTRAINT app_secrets_secret_class_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_secrets DROP CONSTRAINT IF EXISTS app_secrets_secret_class_shape;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_config_guard_secrets'::regclass AND conname = 'app_config_guard_secrets_secret_class_v2_chk') THEN
  ALTER TABLE app_config_guard_secrets ADD CONSTRAINT app_config_guard_secrets_secret_class_v2_chk
    CHECK (secret_class IS NULL OR secret_class IN ('persistent', 'ephemeral', 'build')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_config_guard_secrets VALIDATE CONSTRAINT app_config_guard_secrets_secret_class_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_config_guard_secrets DROP CONSTRAINT IF EXISTS app_config_guard_secrets_secret_class_check;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_secret_versions'::regclass AND conname = 'app_secret_versions_secret_class_v2_chk') THEN
  ALTER TABLE app_secret_versions ADD CONSTRAINT app_secret_versions_secret_class_v2_chk
    CHECK (secret_class IN ('persistent', 'ephemeral', 'build')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_secret_versions VALIDATE CONSTRAINT app_secret_versions_secret_class_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_secret_versions DROP CONSTRAINT IF EXISTS app_secret_versions_secret_class_check;
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM app_secrets WHERE secret_class = 'build')
  OR EXISTS (SELECT 1 FROM app_config_guard_secrets WHERE secret_class = 'build')
  OR EXISTS (SELECT 1 FROM app_secret_versions WHERE secret_class = 'build') THEN
  RAISE EXCEPTION 'build-only secrets exist; set them persistent or delete them before rolling back this migration';
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_secrets'::regclass AND conname = 'app_secrets_secret_class_shape') THEN
  ALTER TABLE app_secrets ADD CONSTRAINT app_secrets_secret_class_shape
    CHECK (secret_class IN ('persistent', 'ephemeral')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_secrets VALIDATE CONSTRAINT app_secrets_secret_class_shape;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_secrets DROP CONSTRAINT IF EXISTS app_secrets_secret_class_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_config_guard_secrets'::regclass AND conname = 'app_config_guard_secrets_secret_class_check') THEN
  ALTER TABLE app_config_guard_secrets ADD CONSTRAINT app_config_guard_secrets_secret_class_check
    CHECK (secret_class IS NULL OR secret_class IN ('persistent', 'ephemeral')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_config_guard_secrets VALIDATE CONSTRAINT app_config_guard_secrets_secret_class_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_config_guard_secrets DROP CONSTRAINT IF EXISTS app_config_guard_secrets_secret_class_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_secret_versions'::regclass AND conname = 'app_secret_versions_secret_class_check') THEN
  ALTER TABLE app_secret_versions ADD CONSTRAINT app_secret_versions_secret_class_check
    CHECK (secret_class IN ('persistent', 'ephemeral')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_secret_versions VALIDATE CONSTRAINT app_secret_versions_secret_class_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_secret_versions DROP CONSTRAINT IF EXISTS app_secret_versions_secret_class_v2_chk;
-- +goose StatementEnd
