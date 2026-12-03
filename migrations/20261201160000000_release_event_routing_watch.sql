-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE release_event_routing_watches (
    window_id uuid PRIMARY KEY REFERENCES release_event_windows(id) ON DELETE CASCADE,
    checked_revision bigint NOT NULL CHECK (checked_revision >= 0),
    checked_at timestamptz NOT NULL
);

CREATE TABLE release_event_routing_incidents (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    window_id uuid NOT NULL REFERENCES release_event_windows(id) ON DELETE CASCADE,
    opened_at timestamptz NOT NULL,
    resolved_at timestamptz CHECK (resolved_at >= opened_at),
    code text NOT NULL CHECK (code IN ('subscriber_deployment_changed', 'subscriber_route_missing',
        'subscriber_route_changed', 'unexpected_subscription_match')),
    fixture text NOT NULL,
    app text NOT NULL,
    subscription_id text NOT NULL
);

CREATE UNIQUE INDEX release_event_routing_incidents_open_idx
    ON release_event_routing_incidents(window_id) WHERE resolved_at IS NULL;
CREATE INDEX release_event_routing_incidents_window_idx
    ON release_event_routing_incidents(window_id, opened_at DESC, id DESC);

-- Use the current full-traffic release window, including the project
-- production lane if one is active.
CREATE VIEW serving_release_event_routing_windows AS
SELECT w.id AS window_id, w.deployment_id, a.id AS app_id, a.account_id, a.slug, d.revision,
       coalesce(f.revision, 0)::bigint AS routing_revision
FROM release_event_windows w
JOIN release_event_handler_check_subscribers s ON s.deployment_id = w.deployment_id
JOIN release_event_handler_checks c ON c.deployment_id = w.deployment_id AND c.status = 'passed'
JOIN deployments d ON d.id = w.deployment_id AND d.app_id = w.app_id
JOIN apps a ON a.id = w.app_id AND a.status <> 'deleted'
LEFT JOIN release_event_routing_fences f ON f.account_id = a.account_id
WHERE w.closed_at IS NULL AND d.status = 'live' AND d.deleted_at IS NULL AND d.traffic_percent = 100
  AND d.scope IN ('', 'default', 'production') AND c.artifact = release_event_handler_artifact(d)
  AND (d.scope = 'production' OR NOT EXISTS (
    SELECT 1 FROM deployments p WHERE p.app_id = a.id AND p.scope = 'production'
      AND p.status = 'live' AND p.deleted_at IS NULL AND p.traffic_percent > 0))
  AND NOT EXISTS (
    SELECT 1 FROM project_release_sets p
    LEFT JOIN project_release_members m ON m.release_id = p.id AND m.app_id = a.id
    WHERE p.project_id = a.project_id AND p.account_id = a.account_id AND p.environment_slug = 'production'
      AND p.active AND m.deployment_id IS DISTINCT FROM d.id);

CREATE FUNCTION wake_release_event_routing_watch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- PostgreSQL coalesces identical notices in one transaction. The
    -- revision remains available to catch up after a missed wake.
    PERFORM pg_notify('release_event_routing_changed', '');
    RETURN NULL;
END $$;

CREATE TRIGGER wake_release_event_routing_watch
    AFTER INSERT OR UPDATE OF revision ON release_event_routing_fences
    FOR EACH ROW EXECUTE FUNCTION wake_release_event_routing_watch();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER wake_release_event_routing_watch ON release_event_routing_fences;
DROP FUNCTION wake_release_event_routing_watch();
DROP VIEW serving_release_event_routing_windows;
DROP TABLE release_event_routing_incidents;
DROP TABLE release_event_routing_watches;
-- +goose StatementEnd
