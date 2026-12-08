-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Replay workers from an earlier release only claim work from their own table.
CREATE TABLE IF NOT EXISTS saved_preview_rollout_investigations (
    app_id uuid NOT NULL,
    attempt_id text NOT NULL,
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    enqueued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    collect_after timestamptz DEFAULT clock_timestamp(),
    completed_at timestamptz,
    evidence jsonb,
    PRIMARY KEY (app_id, attempt_id),
    FOREIGN KEY (app_id, attempt_id) REFERENCES saved_preview_rollout_transitions (app_id, attempt_id) ON DELETE CASCADE,
    CHECK ((collect_after IS NOT NULL AND completed_at IS NULL AND evidence IS NULL)
        OR (collect_after IS NULL AND completed_at IS NOT NULL AND evidence IS NOT NULL AND jsonb_typeof(evidence) = 'object'))
);

CREATE INDEX IF NOT EXISTS saved_preview_rollout_investigations_due
    ON saved_preview_rollout_investigations (collect_after, app_id, attempt_id)
    WHERE collect_after IS NOT NULL;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE ON saved_preview_rollout_investigations TO faas_runtime;
    END IF;
END;
$$;
-- +goose StatementEnd

-- Enqueue in the same transaction that restores the predecessor. A manual
-- abort without a confirmed failure does not produce an investigation.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_saved_preview_rollout_investigation() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    EXECUTE format($enqueue$
        INSERT INTO %1$I.saved_preview_rollout_investigations (app_id, attempt_id)
        SELECT r.app_id, r.attempt_id
        FROM %1$I.deployment_promotion_receipts r
        CROSS JOIN LATERAL (SELECT r.serving_verification->'comparison_canary' AS check_result) checks
        WHERE r.app_id = $1 AND r.attempt_id = $2
          AND check_result->>'status' = 'failed'
          AND check_result #>> '{candidate,status}' = 'failed'
          AND check_result #>> '{candidate,http_status}' ~ '^5[0-9]{2}$'
          AND check_result #>> '{candidate,expected_deployment_id}' = r.deployment_id::text
          AND check_result #>> '{candidate,observed_deployment_id}' = r.deployment_id::text
          AND check_result #>> '{predecessor,status}' = 'verified'
          AND check_result #>> '{predecessor,observed_deployment_id}' = r.expected_serving_deployment_id::text
        ON CONFLICT (app_id, attempt_id) DO NOTHING
    $enqueue$, TG_TABLE_SCHEMA)
    USING NEW.app_id, NEW.attempt_id;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER saved_preview_rollout_investigate_abort
AFTER INSERT ON saved_preview_rollout_transitions
FOR EACH ROW WHEN (NEW.rollout_state = 'aborted')
EXECUTE FUNCTION enqueue_saved_preview_rollout_investigation();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER saved_preview_rollout_investigate_abort ON saved_preview_rollout_transitions;
DROP FUNCTION enqueue_saved_preview_rollout_investigation();
DROP TABLE saved_preview_rollout_investigations;
