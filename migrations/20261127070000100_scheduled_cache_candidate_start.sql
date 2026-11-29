-- +goose Up
ALTER TABLE scheduled_releases
    ADD COLUMN cache_start_candidate boolean NOT NULL DEFAULT false,
    ADD COLUMN cache_candidate_start text NOT NULL DEFAULT '',
    ADD COLUMN cache_candidate_start_detail text NOT NULL DEFAULT '',
    ADD CONSTRAINT scheduled_cache_candidate_start_plan CHECK (NOT cache_start_candidate OR cache_plan_version <> ''),
    ADD CONSTRAINT scheduled_cache_candidate_start_state CHECK (
        cache_candidate_start IN ('', 'starting', 'already_running', 'started', 'failed')
    );

CREATE INDEX scheduled_cache_candidate_start_due_idx ON scheduled_releases (release_at, id)
    WHERE state = 'scheduled' AND cache_start_candidate AND cache_candidate_start = '';

-- +goose Down
DROP INDEX scheduled_cache_candidate_start_due_idx;
ALTER TABLE scheduled_releases
    DROP COLUMN cache_start_candidate,
    DROP COLUMN cache_candidate_start,
    DROP COLUMN cache_candidate_start_detail;
