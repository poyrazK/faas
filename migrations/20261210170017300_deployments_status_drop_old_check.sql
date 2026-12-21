-- filename: 20261210170017300_deployments_status_drop_old_check.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261209221722 amendment 2: deployments_status_v2_check, validated by
-- 20261210170017200, replaces the narrower check that refused 'built'.
ALTER TABLE deployments DROP CONSTRAINT IF EXISTS deployments_status_check;

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'deployments_status_check' AND conrelid = 'deployments'::regclass) THEN
        ALTER TABLE deployments ADD CONSTRAINT deployments_status_check
          CHECK (status IN ('pending', 'building', 'imaging', 'snapshotting',
                            'live', 'failed', 'superseded', 'cancelled')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
