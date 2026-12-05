-- filename: 20261205152526452_upstream_base_runtime.sql
-- migration-compat: expand
-- ADR-20261205152258: a registry image whose layer chain starts with an
-- indexed upstream base (node:22-alpine and friends) records that base as its
-- runtime_base, upstream-<catalog name>-<24 hex of the amd64 manifest digest>,
-- and schedd boots it as drive0. deployments_runtime_base_check is widened
-- online, as migration 20261029134512301 did: a widened copy NOT VALID,
-- validate, drop the old constraint, re-add the old name from the copy NOT
-- VALID, validate, drop the copy.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployments'::regclass AND conname = 'deployments_runtime_base_check_v3') THEN RETURN; END IF;
 IF position('upstream-' in coalesce((SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conrelid = 'deployments'::regclass AND conname = 'deployments_runtime_base_check'),'')) > 0 THEN RETURN; END IF;
 ALTER TABLE deployments ADD CONSTRAINT deployments_runtime_base_check_v3 CHECK (runtime_base IN ('','node22','node24','python312','python313')
  OR runtime_base ~ '^upstream-[a-z0-9]+(-[a-z0-9]+)*-[a-f0-9]{24}$') NOT VALID;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployments'::regclass AND conname = 'deployments_runtime_base_check_v3') THEN
  ALTER TABLE deployments VALIDATE CONSTRAINT deployments_runtime_base_check_v3;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployments'::regclass AND conname = 'deployments_runtime_base_check_v3') THEN
  ALTER TABLE deployments DROP CONSTRAINT IF EXISTS deployments_runtime_base_check;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ DECLARE widened text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'deployments'::regclass AND conname = 'deployments_runtime_base_check') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO widened FROM pg_constraint WHERE conrelid = 'deployments'::regclass AND conname = 'deployments_runtime_base_check_v3';
 EXECUTE 'ALTER TABLE deployments ADD CONSTRAINT deployments_runtime_base_check ' || widened || ' NOT VALID';
END $$;
-- +goose StatementEnd
ALTER TABLE deployments VALIDATE CONSTRAINT deployments_runtime_base_check;
ALTER TABLE deployments DROP CONSTRAINT IF EXISTS deployments_runtime_base_check_v3;

-- +goose Down
SET lock_timeout = '5s';
-- Narrowing fails while any deployment records an upstream base; roll those
-- deployments back first.
ALTER TABLE deployments DROP CONSTRAINT IF EXISTS deployments_runtime_base_check_v3;
ALTER TABLE deployments ADD CONSTRAINT deployments_runtime_base_check_v3 CHECK (runtime_base IN ('','node22','node24','python312','python313')) NOT VALID;
ALTER TABLE deployments VALIDATE CONSTRAINT deployments_runtime_base_check_v3;
ALTER TABLE deployments DROP CONSTRAINT IF EXISTS deployments_runtime_base_check;
-- +goose StatementBegin
DO $$ DECLARE narrowed text;
BEGIN
 SELECT pg_get_constraintdef(oid) INTO narrowed FROM pg_constraint WHERE conrelid = 'deployments'::regclass AND conname = 'deployments_runtime_base_check_v3';
 EXECUTE 'ALTER TABLE deployments ADD CONSTRAINT deployments_runtime_base_check ' || narrowed || ' NOT VALID';
END $$;
-- +goose StatementEnd
ALTER TABLE deployments VALIDATE CONSTRAINT deployments_runtime_base_check;
ALTER TABLE deployments DROP CONSTRAINT IF EXISTS deployments_runtime_base_check_v3;
