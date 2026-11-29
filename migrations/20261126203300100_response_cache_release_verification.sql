-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'response_cache_publications'::regclass AND attname = 'expected_release_id' AND NOT attisdropped
    ) THEN
        ALTER TABLE response_cache_publications
            ADD COLUMN expected_release_id text NOT NULL DEFAULT ''
                CHECK (octet_length(expected_release_id) <= 128),
            ADD COLUMN observed_release_id text NOT NULL DEFAULT ''
                CHECK (octet_length(observed_release_id) <= 128),
            DROP CONSTRAINT response_cache_publications_state_check,
            ADD CONSTRAINT response_cache_publications_state_check CHECK (state IN (
                'queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app',
                'verified_queued', 'verified_waiting_for_app', 'refreshing', 'publishing', 'active', 'failed'
            ));

        DROP INDEX response_cache_publications_ready_idx;
        CREATE INDEX response_cache_publications_ready_idx ON response_cache_publications (next_attempt_at)
            WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app');
        DROP INDEX response_cache_publications_inflight_idx;
        CREATE UNIQUE INDEX response_cache_publications_inflight_idx ON response_cache_publications (app_id, rule_id)
            WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'verified_queued', 'verified_waiting_for_app', 'refreshing');
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- The old worker cannot enforce the release expectation on unfinished jobs.
UPDATE response_cache_publications SET state = 'failed', reason = 'policy_changed', lease_until = NULL
WHERE state IN ('verified_queued', 'verified_waiting_for_app') OR (state = 'refreshing' AND expected_release_id <> '');

ALTER TABLE response_cache_publications
    DROP COLUMN expected_release_id,
    DROP COLUMN observed_release_id,
    DROP CONSTRAINT response_cache_publications_state_check,
    ADD CONSTRAINT response_cache_publications_state_check CHECK (state IN (
        'queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'refreshing', 'publishing', 'active', 'failed'
    ));

DROP INDEX response_cache_publications_ready_idx;
CREATE INDEX response_cache_publications_ready_idx ON response_cache_publications (next_attempt_at)
    WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app');
DROP INDEX response_cache_publications_inflight_idx;
CREATE UNIQUE INDEX response_cache_publications_inflight_idx ON response_cache_publications (app_id, rule_id)
    WHERE state IN ('queued', 'waiting_for_app', 'group_queued', 'group_waiting_for_app', 'refreshing');
