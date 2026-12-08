-- filename: 20261208111212100_environment_change_notices.sql
-- migration-compat: expand

-- Protected environment approvals, slice 1b: an environment's own expiry for
-- held changes and the channels told about them, and the release-approval
-- event names that carry held changes. Constraints are added NOT VALID; the
-- next migration validates them.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- NULL keeps api.ProtectedChangeTTLDefault.
ALTER TABLE project_environments
    ADD COLUMN IF NOT EXISTS change_ttl_seconds integer,
    ADD COLUMN IF NOT EXISTS change_notify_channel_ids uuid[] NOT NULL DEFAULT '{}';

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environments'::regclass
            AND conname = 'project_environments_change_ttl_check'
    ) THEN
        ALTER TABLE project_environments ADD CONSTRAINT project_environments_change_ttl_check
            CHECK (change_ttl_seconds IS NULL OR change_ttl_seconds BETWEEN 3600 AND 1209600) NOT VALID;
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'project_environments'::regclass
            AND conname = 'project_environments_change_notify_check'
    ) THEN
        ALTER TABLE project_environments ADD CONSTRAINT project_environments_change_notify_check
            CHECK (cardinality(change_notify_channel_ids) <= 5) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- Set once when a pending change's expiry is announced.
ALTER TABLE environment_changes
    ADD COLUMN IF NOT EXISTS expiry_notified_at timestamp with time zone;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conrelid = 'release_approval_events'::regclass
            AND conname = 'release_approval_events_env_change_event_check'
    ) THEN
        ALTER TABLE release_approval_events ADD CONSTRAINT release_approval_events_env_change_event_check CHECK (
                event IN ('requested', 'approved', 'rejected', 'expired', 'schedule_started', 'schedule_blocked',
                    'environment_change_requested', 'environment_change_approved',
                    'environment_change_rejected', 'environment_change_expired')
                OR (event ~ '^cache_refresh_failed:[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}:'
                    AND event = 'cache_refresh_failed:' || split_part(event, ':', 2) || ':' || channel_ids[1]::text
                    AND cardinality(channel_ids) = 1)
                OR (event = 'canary_cache_held:' || channel_ids[1]::text AND cardinality(channel_ids) = 1)
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM release_approval_events WHERE event LIKE 'environment\_change\_%';
ALTER TABLE release_approval_events DROP CONSTRAINT IF EXISTS release_approval_events_env_change_event_check;
ALTER TABLE environment_changes DROP COLUMN IF EXISTS expiry_notified_at;
ALTER TABLE project_environments
    DROP CONSTRAINT IF EXISTS project_environments_change_notify_check,
    DROP CONSTRAINT IF EXISTS project_environments_change_ttl_check,
    DROP COLUMN IF EXISTS change_notify_channel_ids,
    DROP COLUMN IF EXISTS change_ttl_seconds;
