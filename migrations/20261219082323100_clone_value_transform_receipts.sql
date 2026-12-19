-- filename: 20261219082323100_clone_value_transform_receipts.sql
-- migration-compat: expand
-- ADR-590 amendment 2026-12-18 (slice 4A): a full clone changes some of a
-- stage's values on purpose (fresh Auth signing keys, in-project URLs, held
-- outbound providers). The materialization transaction records, per app, the
-- digest of how the stage's values differ from the captured ones, so
-- publication can prove the stage holds exactly that change and nothing else.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS project_environment_clone_value_transforms (
 operation_id uuid        NOT NULL REFERENCES project_environment_clone_operations(id) ON DELETE CASCADE,
 app_id       uuid        NOT NULL CHECK (app_id <> '00000000-0000-0000-0000-000000000000'::uuid),
 diff_sha256  text        NOT NULL CHECK (diff_sha256 ~ '^[a-f0-9]{64}$'),
 created_at   timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY (operation_id, app_id)
);
COMMENT ON TABLE project_environment_clone_value_transforms IS
    'ADR-590 am. 2026-12-18: digest of the intended difference between a clone''s captured values and its stage values, per app.';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='faas_runtime') THEN
  GRANT SELECT, INSERT ON project_environment_clone_value_transforms TO faas_runtime;
 END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS project_environment_clone_value_transforms;
