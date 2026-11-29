-- +goose Up
ALTER TABLE scheduled_releases
    ADD COLUMN cache_plan_version text NOT NULL DEFAULT '',
    ADD COLUMN cache_failure_policy text NOT NULL DEFAULT '',
    ADD COLUMN cache_outcome text NOT NULL DEFAULT '',
    ADD COLUMN cache_detail text NOT NULL DEFAULT '',
    ADD COLUMN cache_claim_id uuid,
    ADD COLUMN cache_claim_until timestamptz,
    ADD CONSTRAINT scheduled_release_cache_policy CHECK (
        (cache_plan_version = '' AND cache_failure_policy = '')
        OR (cache_plan_version <> '' AND cache_failure_policy IN ('hold', 'regular_refresh'))
    ),
    ADD CONSTRAINT scheduled_release_cache_outcome CHECK (
        cache_outcome IN ('', 'prepared', 'regular_refresh')
    );

ALTER TABLE response_cache_preparations
    ADD COLUMN scheduled_release_id uuid REFERENCES scheduled_releases(id) ON DELETE SET NULL;
CREATE INDEX response_cache_preparation_schedule_idx ON response_cache_preparations(scheduled_release_id)
    WHERE scheduled_release_id IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION discard_unused_scheduled_cache() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM response_cache_preparations
    WHERE scheduled_release_id = NEW.id AND publication_id IS NULL;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER discard_unused_scheduled_cache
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
