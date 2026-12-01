-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE scheduled_releases
    ADD COLUMN IF NOT EXISTS cache_plan_version text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS cache_failure_policy text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS cache_outcome text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS cache_detail text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS cache_claim_id uuid,
    ADD COLUMN IF NOT EXISTS cache_claim_until timestamptz;

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'scheduled_releases'::regclass
            AND conname = 'scheduled_release_cache_policy'
    ) THEN
        ALTER TABLE scheduled_releases ADD CONSTRAINT scheduled_release_cache_policy CHECK (
                (cache_plan_version = '' AND cache_failure_policy = '')
                OR (cache_plan_version <> '' AND cache_failure_policy IN ('hold', 'regular_refresh'))
            ) NOT VALID;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'scheduled_releases'::regclass
            AND conname = 'scheduled_release_cache_outcome'
    ) THEN
        ALTER TABLE scheduled_releases ADD CONSTRAINT scheduled_release_cache_outcome CHECK (
                cache_outcome IN ('', 'prepared', 'regular_refresh')
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE response_cache_preparations
    ADD COLUMN IF NOT EXISTS scheduled_release_id uuid REFERENCES scheduled_releases(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS response_cache_preparation_schedule_idx ON response_cache_preparations(scheduled_release_id)
    WHERE scheduled_release_id IS NOT NULL;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION discard_unused_scheduled_cache() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM response_cache_preparations
    WHERE scheduled_release_id = NEW.id AND publication_id IS NULL;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER discard_unused_scheduled_cache
    AFTER UPDATE OF state ON scheduled_releases
    FOR EACH ROW WHEN (
        OLD.state = 'scheduled' AND NEW.state <> 'scheduled'
        AND (NEW.state <> 'started' OR NEW.cache_outcome = 'regular_refresh')
        AND OLD.cache_plan_version <> ''
    ) EXECUTE FUNCTION discard_unused_scheduled_cache();

-- +goose Down
DROP TRIGGER discard_unused_scheduled_cache ON scheduled_releases;
DROP FUNCTION discard_unused_scheduled_cache();
DROP INDEX response_cache_preparation_schedule_idx;
ALTER TABLE response_cache_preparations DROP COLUMN scheduled_release_id;
ALTER TABLE scheduled_releases
    DROP COLUMN cache_plan_version,
    DROP COLUMN cache_failure_policy,
    DROP COLUMN cache_outcome,
    DROP COLUMN cache_detail,
    DROP COLUMN cache_claim_id,
    DROP COLUMN cache_claim_until;
