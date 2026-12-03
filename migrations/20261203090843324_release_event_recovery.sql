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

-- Follow production lane precedence before testing for a full cutover. A
-- named production canary still takes precedence over a full default release.
CREATE FUNCTION full_production_event_release(application uuid) RETURNS uuid
LANGUAGE sql STABLE AS $$
    SELECT serving.id
    FROM (
        SELECT d.id, d.traffic_percent, d.canary_total_steps, d.rollout_state
        FROM deployments d
        WHERE d.app_id = application AND d.status = 'live' AND d.deleted_at IS NULL
          AND d.traffic_percent > 0 AND d.scope IN ('', 'default', 'production')
        ORDER BY (d.scope = 'production') DESC, d.traffic_percent DESC, d.id LIMIT 1
    ) serving
    WHERE serving.traffic_percent = 100
      AND (serving.canary_total_steps = 0 OR serving.rollout_state = 'complete');
$$;

-- Seed the current serving release for apps with tracked subscriptions. No
-- predecessor is inferred for a cutover before the acceptance fence.
INSERT INTO release_event_windows (app_id, deployment_id, opened_at)
SELECT tracked.app_id, serving.id, clock_timestamp()
FROM (SELECT DISTINCT app_id FROM deployment_event_subscription_intents WHERE release_config IS NOT NULL) tracked
CROSS JOIN LATERAL full_production_event_release(tracked.app_id) serving(id)
WHERE serving.id IS NOT NULL;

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
DROP FUNCTION full_production_event_release(uuid);
DROP TABLE release_event_windows;
-- +goose StatementEnd
