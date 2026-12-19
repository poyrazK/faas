-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- A release notification that fails before any provider call (dashboard
-- link, channel lookup, release gate) goes back to the queue after a delay
-- instead of staying claimed. A provider call is still never replayed.
ALTER TABLE funnel_release_monitor_checks
    ADD COLUMN dispatch_attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN dispatch_retry_at timestamptz,
    ADD CONSTRAINT funnel_release_monitor_checks_dispatch_attempts_chk CHECK (dispatch_attempts >= 0);

ALTER TABLE release_recovery_closeouts
    ADD COLUMN dispatch_attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN dispatch_retry_at timestamptz,
    ADD CONSTRAINT release_recovery_closeouts_dispatch_attempts_chk CHECK (dispatch_attempts >= 0);

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_recovery_closeouts
    DROP CONSTRAINT release_recovery_closeouts_dispatch_attempts_chk,
    DROP COLUMN dispatch_retry_at,
    DROP COLUMN dispatch_attempts;

ALTER TABLE funnel_release_monitor_checks
    DROP CONSTRAINT funnel_release_monitor_checks_dispatch_attempts_chk,
    DROP COLUMN dispatch_retry_at,
    DROP COLUMN dispatch_attempts;
