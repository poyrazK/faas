-- filename: 20261129153721959_enable_cache_release_notifications.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- The validated replacement checks still accept every value written by the previous release.
ALTER TABLE release_approval_events
    DROP CONSTRAINT IF EXISTS release_approval_events_event_check,
    DROP CONSTRAINT IF EXISTS release_approval_events_state_check;

-- +goose Down
-- The earlier cache migrations remove their notification rows before validating these checks.
ALTER TABLE release_approval_events
    ADD CONSTRAINT release_approval_events_event_check
        CHECK (event IN ('requested', 'approved', 'rejected', 'expired', 'schedule_started', 'schedule_blocked')) NOT VALID,
    ADD CONSTRAINT release_approval_events_state_check CHECK (state IN ('pending', 'delivered', 'failed')) NOT VALID;
