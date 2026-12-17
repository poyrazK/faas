-- filename: 20261216214233100_environment_change_rollbacks.sql
-- migration-compat: expand
-- ADR-20261205155648 slices 2–4: a rollback, or a configuration, scaling or
-- routing request, a developer makes in a protected environment waits as a
-- held change. A rollback's target lives in its own column, so a release
-- still running beside this one never mistakes it for a held deploy's change
-- (those are found by deployment_id). A held request keeps only its
-- fingerprint, never its body: the requester repeats it once approved, and
-- applied_at records that it, or an approved rollback, was used (amendment 6). The widened kind check
-- is added NOT VALID; the next migration validates it, drops the old one and
-- builds the pending-rollback index.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE environment_changes
    ADD COLUMN IF NOT EXISTS rollback_deployment_id uuid REFERENCES deployments(id) ON DELETE CASCADE,
    ADD COLUMN IF NOT EXISTS request_fingerprint text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS applied_at timestamp with time zone;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'environment_changes'::regclass
            AND conname = 'environment_changes_kind_v2_check'
    ) THEN
        ALTER TABLE environment_changes ADD CONSTRAINT environment_changes_kind_v2_check
            CHECK (kind IN ('deploy', 'rollback', 'config', 'scaling', 'routing')) NOT VALID;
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
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'environment_changes'::regclass
            AND conname = 'environment_changes_request_check'
    ) THEN
        ALTER TABLE environment_changes ADD CONSTRAINT environment_changes_request_check CHECK (
            (kind IN ('config', 'scaling', 'routing')) = (request_fingerprint <> '')
            AND (kind NOT IN ('config', 'scaling', 'routing') OR (deployment_id IS NULL AND requested_by_account_id IS NOT NULL))
            AND (applied_at IS NULL OR (state = 'approved' AND kind <> 'deploy'))
            AND length(request_fingerprint) <= 128
        ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM environment_changes WHERE kind <> 'deploy';
ALTER TABLE environment_changes
    DROP CONSTRAINT IF EXISTS environment_changes_request_check,
    DROP CONSTRAINT IF EXISTS environment_changes_rollback_check,
    DROP CONSTRAINT IF EXISTS environment_changes_kind_v2_check,
    DROP COLUMN IF EXISTS applied_at,
    DROP COLUMN IF EXISTS request_fingerprint,
    DROP COLUMN IF EXISTS rollback_deployment_id;
