-- filename: 20261209084129200_environment_change_notices_validate.sql
-- migration-compat: expand

-- Validates the previous migration's checks. The widened event check accepts
-- every value the previous one did, so that one is dropped here.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_environments
    VALIDATE CONSTRAINT project_environments_change_ttl_check,
    VALIDATE CONSTRAINT project_environments_change_notify_check;

ALTER TABLE release_approval_events
    VALIDATE CONSTRAINT release_approval_events_env_change_event_check,
    DROP CONSTRAINT IF EXISTS release_approval_events_cache_event_check;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM release_approval_events WHERE event LIKE 'environment\_change\_%';
ALTER TABLE release_approval_events ADD CONSTRAINT release_approval_events_cache_event_check CHECK (
        event IN ('requested', 'approved', 'rejected', 'expired', 'schedule_started', 'schedule_blocked')
        OR (event ~ '^cache_refresh_failed:[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}:'
            AND event = 'cache_refresh_failed:' || split_part(event, ':', 2) || ':' || channel_ids[1]::text
            AND cardinality(channel_ids) = 1)
        OR (event = 'canary_cache_held:' || channel_ids[1]::text AND cardinality(channel_ids) = 1)
    ) NOT VALID;
