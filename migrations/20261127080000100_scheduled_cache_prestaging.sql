-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE scheduled_releases
    ADD COLUMN IF NOT EXISTS cache_prestage_attempt_id uuid,
    ADD COLUMN IF NOT EXISTS cache_used_prestage boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS cache_cutover_delay_reason text NOT NULL DEFAULT '';

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'scheduled_releases'::regclass
            AND conname = 'scheduled_cache_cutover_delay_reason'
    ) THEN
        ALTER TABLE scheduled_releases ADD CONSTRAINT scheduled_cache_cutover_delay_reason CHECK (
                cache_cutover_delay_reason IN ('', 'candidate', 'cache_preparation', 'release_gate')
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
ALTER TABLE scheduled_releases
    DROP COLUMN cache_prestage_attempt_id,
    DROP COLUMN cache_used_prestage,
    DROP COLUMN cache_cutover_delay_reason;
