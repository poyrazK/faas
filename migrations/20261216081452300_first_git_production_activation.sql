-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = to_regclass('deployments_first_git_activation_pending_idx')
          AND NOT indisvalid
    ) THEN
        EXECUTE 'DROP INDEX deployments_first_git_activation_pending_idx';
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS deployments_first_git_activation_pending_idx
    ON deployments ((stage_state->'first_git_production_activation'->>'next_check_at'), id)
    WHERE stage_state->'first_git_production_activation'->>'status' = 'pending';

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS deployments_first_git_activation_pending_idx;
