-- migration-compat: expand
-- filename: 20261204181835070_release_event_recovery.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_windows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    previous_deployment_id uuid,
    -- Keep the checked restoration proof even after its graph expires.
    checked_project_rollback_id uuid,
    opened_at timestamptz NOT NULL,
    closed_at timestamptz,
    replacement_deployment_id uuid,
    CHECK (closed_at IS NOT NULL OR replacement_deployment_id IS NULL),
    CHECK (closed_at IS NULL OR closed_at >= opened_at)
);
CREATE UNIQUE INDEX IF NOT EXISTS release_event_windows_open_idx ON release_event_windows(app_id) WHERE closed_at IS NULL;
CREATE INDEX IF NOT EXISTS release_event_windows_deployment_idx ON release_event_windows(deployment_id, opened_at DESC);

-- Seed the current serving release for apps with tracked subscriptions. No
-- predecessor is inferred for a cutover before the acceptance fence.
INSERT INTO release_event_windows (app_id, deployment_id, opened_at)
SELECT tracked.app_id, serving.id, clock_timestamp()
FROM (SELECT DISTINCT app_id FROM deployment_event_subscription_intents WHERE release_config IS NOT NULL) tracked
CROSS JOIN LATERAL full_production_event_release(tracked.app_id) serving(id)
WHERE serving.id IS NOT NULL;

-- Lock before the existing event trigger reads the original subscription
-- snapshot. Both triggers run in name order at BEFORE INSERT.
CREATE OR REPLACE FUNCTION lock_release_event_acceptance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind = 'event.published' AND NEW.subject IS NOT NULL THEN
        PERFORM pg_advisory_xact_lock_shared(hashtextextended('canary-event-loss:' || NEW.subject::text, 0));
    END IF;
    RETURN NEW;
END;
$$;
CREATE OR REPLACE TRIGGER event_release_acceptance_fence BEFORE INSERT ON events
    FOR EACH ROW EXECUTE FUNCTION lock_release_event_acceptance();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER event_release_acceptance_fence ON events;
DROP FUNCTION lock_release_event_acceptance();
DROP TABLE release_event_windows;
-- +goose StatementEnd
