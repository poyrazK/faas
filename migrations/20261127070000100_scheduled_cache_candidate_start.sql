-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE scheduled_releases
    ADD COLUMN IF NOT EXISTS cache_start_candidate boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS cache_candidate_start text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS cache_candidate_start_detail text NOT NULL DEFAULT '';

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'scheduled_releases'::regclass
            AND conname = 'scheduled_cache_candidate_start_plan'
    ) THEN
        ALTER TABLE scheduled_releases ADD CONSTRAINT scheduled_cache_candidate_start_plan CHECK (NOT cache_start_candidate OR cache_plan_version <> '') NOT VALID;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'scheduled_releases'::regclass
            AND conname = 'scheduled_cache_candidate_start_state'
    ) THEN
        ALTER TABLE scheduled_releases ADD CONSTRAINT scheduled_cache_candidate_start_state CHECK (
                cache_candidate_start IN ('', 'starting', 'already_running', 'started', 'failed')
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE scheduled_releases
    DROP COLUMN cache_start_candidate,
    DROP COLUMN cache_candidate_start,
    DROP COLUMN cache_candidate_start_detail;
