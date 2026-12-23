-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- A release notification that fails before any provider call (dashboard
-- link, channel lookup, release gate) goes back to the queue after a delay
-- instead of staying claimed. A provider call is still never replayed.
ALTER TABLE funnel_release_monitor_checks
    ADD COLUMN IF NOT EXISTS dispatch_attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS dispatch_retry_at timestamptz;

-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'funnel_release_monitor_checks'::regclass AND conname = 'funnel_release_monitor_checks_dispatch_attempts_chk'
    ) THEN
        ALTER TABLE funnel_release_monitor_checks ADD CONSTRAINT funnel_release_monitor_checks_dispatch_attempts_chk CHECK (dispatch_attempts >= 0);
    END IF;
END
$migration$;
-- +goose StatementEnd

ALTER TABLE release_recovery_closeouts
    ADD COLUMN IF NOT EXISTS dispatch_attempts integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS dispatch_retry_at timestamptz;

-- +goose StatementBegin
DO $migration$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'release_recovery_closeouts'::regclass AND conname = 'release_recovery_closeouts_dispatch_attempts_chk'
    ) THEN
        ALTER TABLE release_recovery_closeouts ADD CONSTRAINT release_recovery_closeouts_dispatch_attempts_chk CHECK (dispatch_attempts >= 0);
    END IF;
END
$migration$;
-- +goose StatementEnd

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
