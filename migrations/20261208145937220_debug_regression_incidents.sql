-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE debug_regression_observations ADD COLUMN IF NOT EXISTS incident_context jsonb;

CREATE TABLE IF NOT EXISTS debug_regression_incidents (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    deployment_id uuid NOT NULL,
    route text NOT NULL,
    detected_at timestamptz NOT NULL,
    resolved_at timestamptz,
    evidence jsonb NOT NULL,
    CONSTRAINT debug_regression_incidents_transition_key UNIQUE (app_id, deployment_id, route, detected_at)
);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_debug_regression_webhooks()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    event_name text;
    event_payload jsonb;
    transition_id timestamptz;
    incident_id uuid;
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.state <> 'active' THEN
            RETURN NEW;
        END IF;
        event_name := 'debug.regression.detected';
        transition_id := NEW.first_detected_at;
    ELSIF NEW.state = 'active' AND OLD.state <> 'active' THEN
        event_name := 'debug.regression.detected';
        transition_id := NEW.first_detected_at;
    ELSIF NEW.state = 'active' AND OLD.kind = 'latency' AND NEW.kind <> 'latency' THEN
        event_name := 'debug.regression.detected';
        transition_id := NEW.first_detected_at;
    ELSIF NEW.state = 'resolved' AND OLD.state <> 'resolved' THEN
        event_name := 'debug.regression.resolved';
        transition_id := NEW.resolved_at;
    ELSE
        RETURN NEW;
    END IF;

    -- The detector supplies the exact baseline and the target's observation
    -- window. Use that window for the sample while the incident is created.
    -- Other producers and pre-existing observations still enqueue normally.
    IF event_name = 'debug.regression.detected' AND NEW.kind IN ('errors', 'latency_and_errors')
       AND NEW.incident_context IS NOT NULL THEN
        INSERT INTO debug_regression_incidents (app_id, deployment_id, route, detected_at, evidence)
        SELECT NEW.app_id, NEW.deployment_id, NEW.route, NEW.first_detected_at,
               jsonb_build_object(
                   'baseline_deployment_id', baseline.id,
                   'window_start', (NEW.incident_context->>'window_start')::timestamptz,
                   'window_end', (NEW.incident_context->>'window_end')::timestamptz,
                   'request_count', NEW.incident_context->'request_count',
                   'baseline_request_count', NEW.incident_context->'baseline_request_count',
                   'error_count', NEW.error_count,
                   'baseline_error_count', NEW.incident_context->'baseline_error_count',
                   'error_rate_pct', NEW.error_rate_pct,
                   'baseline_error_rate_pct', NEW.error_rate_base_pct,
                   'kind', NEW.kind,
                   'sample', CASE WHEN exemplar.id IS NOT NULL THEN jsonb_build_object(
                       'telemetry_id', exemplar.id,
                       'received_at', exemplar.received_at,
                       'http_status', exemplar.status
                   ) END
               )
          FROM apps app
          JOIN deployments target ON target.id = NEW.deployment_id AND target.app_id = app.id
          JOIN deployments baseline ON baseline.app_id = app.id
              AND baseline.id = (NEW.incident_context->>'baseline_deployment_id')::uuid
          LEFT JOIN LATERAL (
               SELECT t.id, t.received_at, t.status
                 FROM request_telemetry t
                WHERE t.app_id = NEW.app_id AND t.deployment_id = NEW.deployment_id
                  AND t.account_id = app.account_id AND t.route = NEW.route
                  AND t.received_at >= (NEW.incident_context->>'window_start')::timestamptz
                  AND t.received_at < (NEW.incident_context->>'window_end')::timestamptz
                  AND t.status BETWEEN 500 AND 599 AND t.count = 1
                  AND NOT t.platform_refusal AND NOT t.deployment_pinned
                ORDER BY t.received_at DESC, t.id DESC LIMIT 1
          ) exemplar ON true
         WHERE app.id = NEW.app_id AND app.status <> 'deleted'
           AND coalesce(app.preview_of_slug, '') = ''
           AND target.scope = 'default' AND baseline.scope = 'default'
           AND target.id <> baseline.id
        ON CONFLICT (app_id, deployment_id, route, detected_at) DO NOTHING;
    ELSIF event_name = 'debug.regression.resolved' THEN
        UPDATE debug_regression_incidents
           SET resolved_at = coalesce(resolved_at, NEW.resolved_at)
         WHERE app_id = NEW.app_id AND deployment_id = NEW.deployment_id
           AND route = NEW.route AND detected_at = NEW.first_detected_at;
    END IF;

    SELECT id INTO incident_id FROM debug_regression_incidents
     WHERE app_id = NEW.app_id AND deployment_id = NEW.deployment_id
       AND route = NEW.route AND detected_at = NEW.first_detected_at;

    event_payload := jsonb_build_object(
        'app_id', NEW.app_id,
        'deployment_id', NEW.deployment_id,
        'route', NEW.route,
        'kind', NEW.kind,
        'p95_ms', NEW.p95_ms,
        'p95_base_ms', NEW.p95_base_ms,
        'affected_count', NEW.affected_count,
        'regression_factor', NEW.regression_factor,
        'error_rate_pct', NEW.error_rate_pct,
        'error_rate_base_pct', NEW.error_rate_base_pct,
        'error_count', NEW.error_count,
        'first_detected_at', NEW.first_detected_at,
        'last_detected_at', NEW.last_detected_at,
        'state', NEW.state,
        'transition_id', transition_id,
        'resolved_at', NEW.resolved_at,
        'suspected_dependency', NEW.suspected_dependency
    );

    IF incident_id IS NOT NULL THEN
        event_payload := event_payload || jsonb_build_object('incident_id', 'regression-' || incident_id::text);
    END IF;

    INSERT INTO app_webhook_deliveries
        (webhook_id, app_id, account_id, event, payload)
    SELECT h.id, NEW.app_id, h.account_id, event_name, event_payload
      FROM app_webhooks h
      JOIN apps a ON a.id = NEW.app_id AND a.account_id = h.account_id
     WHERE h.scope = 'app'
       AND h.app_id = NEW.app_id
       AND h.enabled
       AND (cardinality(h.event_filter) = 0 OR event_name = ANY(h.event_filter))
    ON CONFLICT DO NOTHING;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- Incident IDs in signed webhook deliveries remain resolvable.
SELECT 1;
