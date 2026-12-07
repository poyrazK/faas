-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Complete the investigation and create its immutable deliveries together.
-- The investigation UUID is the logical event ID across all recipients.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION deliver_saved_preview_rollout_investigation() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    event_name CONSTANT text := 'rollout.investigation.ready';
BEGIN
    -- The existing delivery fence looks up the app in the source schema.
    PERFORM set_config('search_path', format('pg_catalog, %I, pg_temp', TG_TABLE_SCHEMA), true);
    EXECUTE format($deliver$
        INSERT INTO %1$I.app_webhook_deliveries (source_event_id, webhook_id, app_id, account_id, event, payload)
        SELECT $1, h.id, a.id, a.account_id, $2,
            jsonb_build_object(
                'event_id', $1, 'investigation_id', $1, 'app_id', a.id, 'app', a.slug,
                'status', CASE WHEN jsonb_typeof($5->'last_passing') = 'object'
                    AND $5 #>> '{telemetry,status}' = 'available' THEN 'complete' ELSE 'partial' END,
                'promotion_attempt_id', r.attempt_id, 'deployment_id', r.deployment_id,
                'predecessor_deployment_id', r.expected_serving_deployment_id,
                'candidate_http_status', proof.candidate->'http_status', 'completed_at', $6,
                'history_path', '/dashboard/apps/' || a.slug || '?rollout_attempt=' ||
                    r.attempt_id || '#production-rollout-history'
            ) || CASE WHEN proof.restoration->>'expected_deployment_id' = r.expected_serving_deployment_id
                AND proof.restoration->>'observed_deployment_id' = r.expected_serving_deployment_id
                AND (proof.restoration->>'status' = 'verified' AND proof.restoration->>'http_status' ~ '^2[0-9]{2}$'
                  OR proof.restoration->>'status' = 'failed' AND proof.restoration->>'http_status' ~ '^[345][0-9]{2}$')
                THEN jsonb_build_object('restoration', jsonb_build_object(
                    'observed_deployment_id', proof.restoration->>'observed_deployment_id',
                    'http_status', proof.restoration->'http_status', 'checked_at', proof.restoration->'checked_at'))
                ELSE '{}'::jsonb END
              || CASE WHEN jsonb_typeof($5->'last_passing') = 'object'
                AND proof.candidate->>'request_id' ~ '^[0-9a-f]{12}7[0-9a-f]{3}[89ab][0-9a-f]{15}$'
                AND octet_length(r.production_check_path) BETWEEN 1 AND 240
                AND r.production_check_path LIKE '/%%' AND r.production_check_path NOT LIKE '//%%'
                AND r.production_check_path !~ '[?#*{}[:space:][:cntrl:]]' AND strpos(r.production_check_path, chr(92)) = 0
                THEN jsonb_build_object('repair_lookup', jsonb_build_object('tool', 'gregale_get_promotion_repair',
                    'arguments', jsonb_build_object('app', a.slug, 'promotion_attempt_id', r.attempt_id)))
                ELSE '{}'::jsonb END
        FROM %1$I.saved_preview_rollout_transitions t
        JOIN %1$I.deployment_promotion_receipts r USING (app_id, attempt_id)
        JOIN %1$I.apps a ON a.id = t.app_id
        JOIN %1$I.app_webhooks h ON h.app_id = a.id AND h.account_id = a.account_id
        CROSS JOIN LATERAL (SELECT r.serving_verification #> '{comparison_canary,candidate}' AS candidate,
            r.serving_verification #> '{comparison_canary,restoration}' AS restoration) proof
        WHERE t.app_id = $3 AND t.attempt_id = $4 AND t.rollout_state = 'aborted' AND a.status <> 'deleted'
          AND r.scope = 'default' AND r.serving_verification ? 'staged_preview_check_id'
          AND r.serving_verification #>> '{comparison_canary,status}' = 'failed'
          AND proof.candidate->>'status' = 'failed'
          AND proof.candidate->>'http_status' ~ '^5[0-9]{2}$'
          AND proof.candidate->>'expected_deployment_id' = r.deployment_id::text
          AND proof.candidate->>'observed_deployment_id' = r.deployment_id::text
          AND h.scope = 'app' AND h.enabled AND h.delivery_format <> 'datadog'
          AND (cardinality(h.event_filter) = 0 OR $2 = ANY(h.event_filter))
        ON CONFLICT (source_event_id, webhook_id) WHERE source_event_id IS NOT NULL DO NOTHING
    $deliver$, TG_TABLE_SCHEMA)
    USING NEW.id, event_name, NEW.app_id, NEW.attempt_id, NEW.evidence, NEW.completed_at;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER saved_preview_rollout_investigation_ready
AFTER UPDATE OF completed_at ON saved_preview_rollout_investigations
FOR EACH ROW WHEN (OLD.completed_at IS NULL AND NEW.completed_at IS NOT NULL)
EXECUTE FUNCTION deliver_saved_preview_rollout_investigation();

-- A restoration result can arrive long after the original deployment changed.
-- Wake the same revision check from the retained receipt, using the existing
-- outbox generation and worker.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION refresh_saved_preview_restoration_check() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    EXECUTE format($queue$
        INSERT INTO %1$I.github_check_updates (deployment_id)
        SELECT d.id FROM %1$I.deployments d
        JOIN %1$I.saved_preview_rollout_transitions t ON t.app_id = d.app_id AND t.attempt_id = $3
        WHERE d.id = $1 AND d.app_id = $2 AND d.scope = 'default' AND d.kind = 'github'
          AND t.rollout_state = 'aborted' AND coalesce(d.stage_state->>'staged_response_path', '') <> ''
        ON CONFLICT (deployment_id) DO UPDATE SET
            generation = github_check_updates.generation + 1, status = 'pending', attempts = 0,
            next_attempt_at = now(), last_error = '', processed_at = NULL, updated_at = now()
    $queue$, TG_TABLE_SCHEMA)
    USING NEW.deployment_id, NEW.app_id, NEW.attempt_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER saved_preview_restoration_github_check
AFTER UPDATE OF serving_verification ON deployment_promotion_receipts
FOR EACH ROW WHEN (NEW.scope = 'default' AND NEW.serving_verification ? 'staged_preview_check_id'
    AND jsonb_typeof(NEW.serving_verification #> '{comparison_canary,restoration}') = 'object'
    AND NEW.serving_verification #> '{comparison_canary,restoration}'
        IS DISTINCT FROM OLD.serving_verification #> '{comparison_canary,restoration}')
EXECUTE FUNCTION refresh_saved_preview_restoration_check();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER saved_preview_restoration_github_check ON deployment_promotion_receipts;
DROP FUNCTION refresh_saved_preview_restoration_check();
DROP TRIGGER saved_preview_rollout_investigation_ready ON saved_preview_rollout_investigations;
DROP FUNCTION deliver_saved_preview_rollout_investigation();
