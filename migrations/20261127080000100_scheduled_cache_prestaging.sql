-- +goose Up
ALTER TABLE scheduled_releases
    ADD COLUMN cache_prestage_attempt_id uuid,
    ADD COLUMN cache_used_prestage boolean NOT NULL DEFAULT false,
    ADD COLUMN cache_cutover_delay_reason text NOT NULL DEFAULT '',
    ADD CONSTRAINT scheduled_cache_cutover_delay_reason CHECK (
        cache_cutover_delay_reason IN ('', 'candidate', 'cache_preparation', 'release_gate')
    );

CREATE INDEX scheduled_cache_prestage_due_idx ON scheduled_releases (release_at, id)
    WHERE state = 'scheduled' AND cache_plan_version <> '' AND cache_prestage_attempt_id IS NULL;

-- +goose Down
DROP INDEX scheduled_cache_prestage_due_idx;
ALTER TABLE scheduled_releases
    DROP COLUMN cache_prestage_attempt_id,
    DROP COLUMN cache_used_prestage,
    DROP COLUMN cache_cutover_delay_reason;
