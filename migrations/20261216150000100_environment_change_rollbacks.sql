-- filename: 20261216150000100_environment_change_rollbacks.sql
-- migration-compat: expand
-- ADR-20261205155648 slice 2: a rollback a developer asks for in a protected
-- environment waits as a held change. Its target lives in its own column, so
-- a release still running beside this one never mistakes it for a held
-- deploy's change (those are found by deployment_id). The widened kind check
-- is added NOT VALID; the next migration validates it, drops the old one and
-- builds the pending-rollback index.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE environment_changes
    ADD COLUMN IF NOT EXISTS rollback_deployment_id uuid REFERENCES deployments(id) ON DELETE CASCADE;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'environment_changes'::regclass
            AND conname = 'environment_changes_kind_v2_check'
    ) THEN
        ALTER TABLE environment_changes ADD CONSTRAINT environment_changes_kind_v2_check
            CHECK (kind IN ('deploy', 'rollback')) NOT VALID;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'environment_changes'::regclass
            AND conname = 'environment_changes_rollback_check'
    ) THEN
        ALTER TABLE environment_changes ADD CONSTRAINT environment_changes_rollback_check CHECK (
            (kind = 'rollback') = (rollback_deployment_id IS NOT NULL)
            AND (kind <> 'rollback' OR (app_id IS NOT NULL AND deployment_id IS NULL))
        ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM environment_changes WHERE kind = 'rollback';
ALTER TABLE environment_changes
    DROP CONSTRAINT IF EXISTS environment_changes_rollback_check,
    DROP CONSTRAINT IF EXISTS environment_changes_kind_v2_check,
    DROP COLUMN IF EXISTS rollback_deployment_id;
