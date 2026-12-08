-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- The existing signed delivery ledger retries each recipient independently.
-- Key the logical event by app and attempt, so replay and fan-out keep the ID.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_comparison_rollout_outcome(
    source_schema name, source_app uuid, source_attempt text, outcome text, proof jsonb
) RETURNS void
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    event_name CONSTANT text := 'rollout.outcome.recorded';
    event_id uuid := md5(event_name || ':' || source_app::text || ':' || source_attempt)::uuid;
BEGIN
    -- Delivery guards resolve the source app and its policy in this schema.
    PERFORM set_config('search_path', format('pg_catalog, %I, pg_temp', source_schema), true);
    EXECUTE format($deliver$
        INSERT INTO %1$I.app_webhook_deliveries (source_event_id, webhook_id, app_id, account_id, event, payload)
        SELECT $1, h.id, a.id, a.account_id, $2,
            jsonb_build_object(
                'event_id', $1, 'app_id', a.id, 'app', a.slug, 'status', $3,
                'promotion_attempt_id', r.attempt_id, 'deployment_id', r.deployment_id,
                'predecessor_deployment_id', r.expected_serving_deployment_id,
                'comparison_id', r.incident_repair_check #>> '{target,from_comparison}',
                'finished_at', t.finished_at, 'path', r.incident_repair_check->>'path',
                'history_path', '/dashboard/apps/' || a.slug || '?rollout_attempt=' ||
                    r.attempt_id || '#production-rollout-history'
            ) || CASE WHEN $4 IS NULL THEN '{}'::jsonb ELSE jsonb_build_object('verification', $4) END
        FROM %1$I.comparison_rollout_transitions t
        JOIN %1$I.deployment_promotion_receipts r USING (app_id, attempt_id)
        JOIN %1$I.apps a ON a.id = t.app_id
        JOIN %1$I.app_webhooks h ON h.app_id = a.id AND h.account_id = a.account_id
        WHERE t.app_id = $5 AND t.attempt_id = $6 AND a.status <> 'deleted'
          AND nullif(r.incident_repair_check #>> '{target,from_comparison}', '') IS NOT NULL
          AND nullif(r.incident_repair_check->>'path', '') IS NOT NULL
          AND (t.rollout_state = 'aborted' AND $3 = 'aborted'
               OR t.rollout_state = 'complete' AND $3 IN ('verified', 'failed'))
          AND h.scope = 'app' AND h.enabled AND h.delivery_format <> 'datadog'
          AND (cardinality(h.event_filter) = 0 OR $2 = ANY(h.event_filter))
        ON CONFLICT (source_event_id, webhook_id) WHERE source_event_id IS NOT NULL DO NOTHING
    $deliver$, source_schema)
    USING event_id, event_name, outcome, proof, source_app, source_attempt;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION notify_comparison_rollout_abort() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    EXECUTE format('SELECT %I.enqueue_comparison_rollout_outcome($1, $2, $3, $4, NULL)', TG_TABLE_SCHEMA)
    USING TG_TABLE_SCHEMA, NEW.app_id, NEW.attempt_id, 'aborted'::text;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER comparison_rollout_abort_webhook
AFTER INSERT ON comparison_rollout_transitions
FOR EACH ROW WHEN (NEW.rollout_state = 'aborted')
EXECUTE FUNCTION notify_comparison_rollout_abort();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER comparison_rollout_abort_webhook ON comparison_rollout_transitions;
DROP FUNCTION notify_comparison_rollout_abort();
DROP FUNCTION enqueue_comparison_rollout_outcome(name, uuid, text, text, jsonb);
