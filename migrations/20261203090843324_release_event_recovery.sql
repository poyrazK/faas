-- migration-compat: expand
-- filename: 20261203090843324_release_event_recovery.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE release_event_windows (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    previous_deployment_id uuid,
    opened_at timestamptz NOT NULL,
    closed_at timestamptz,
    replacement_deployment_id uuid,
    CHECK ((closed_at IS NULL) = (replacement_deployment_id IS NULL)),
    CHECK (closed_at IS NULL OR closed_at >= opened_at)
);
CREATE UNIQUE INDEX release_event_windows_open_idx ON release_event_windows(app_id) WHERE closed_at IS NULL;
CREATE INDEX release_event_windows_deployment_idx ON release_event_windows(deployment_id, opened_at DESC);

-- Seed the subscription owner only. No recovery window is inferred for
-- a cutover that happened before the acceptance fence was installed.
INSERT INTO release_event_windows (app_id, deployment_id, opened_at)
SELECT DISTINCT ON (d.app_id) d.app_id, d.id, clock_timestamp()
FROM deployments d JOIN deployment_event_subscription_intents i ON i.deployment_id = d.id
WHERE i.status = 'activated' AND i.release_config IS NOT NULL AND d.status = 'live'
  AND d.deleted_at IS NULL AND d.traffic_percent = 100 AND d.scope IN ('', 'default', 'production')
  AND (d.canary_total_steps = 0 OR d.rollout_state = 'complete')
ORDER BY d.app_id, (d.scope = 'production') DESC, d.created_at DESC, d.id;

-- Lock before the existing event trigger reads the original subscription
-- snapshot. Both triggers run in name order at BEFORE INSERT.
CREATE FUNCTION lock_release_event_acceptance() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind = 'event.published' AND NEW.subject IS NOT NULL THEN
        PERFORM pg_advisory_xact_lock_shared(hashtextextended('canary-event-loss:' || NEW.subject::text, 0));
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER event_release_acceptance_fence BEFORE INSERT ON events
    FOR EACH ROW EXECUTE FUNCTION lock_release_event_acceptance();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER event_release_acceptance_fence ON events;
DROP FUNCTION lock_release_event_acceptance();
DROP TABLE release_event_windows;
-- +goose StatementEnd
