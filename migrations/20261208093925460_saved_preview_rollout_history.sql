-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS saved_preview_rollout_transitions (
    app_id uuid NOT NULL,
    attempt_id text NOT NULL,
    finished_at timestamptz NOT NULL CHECK (isfinite(finished_at)),
    rollout_state text NOT NULL CHECK (rollout_state IN ('complete', 'aborted')),
    PRIMARY KEY (app_id, attempt_id),
    FOREIGN KEY (app_id, attempt_id)
        REFERENCES deployment_promotion_receipts (app_id, attempt_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS saved_preview_rollout_transitions_history_idx
    ON saved_preview_rollout_transitions (app_id, finished_at DESC, attempt_id DESC);

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT ON saved_preview_rollout_transitions TO faas_runtime;
    END IF;
END;
$$;
-- +goose StatementEnd

-- Record saved-preview transitions independently of reusable deployment state.
-- Older control planes can still read their existing replay transition table.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION capture_saved_preview_rollout_transition() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    finished timestamptz := CASE WHEN NEW.rollout_state = 'complete'
                                 THEN NEW.rollout_completed_at ELSE NEW.rollout_aborted_at END;
BEGIN
    EXECUTE format($capture$
        INSERT INTO %1$I.saved_preview_rollout_transitions (app_id, attempt_id, finished_at, rollout_state)
        SELECT r.app_id, r.attempt_id, $4, $5
        FROM %1$I.deployment_promotion_receipts r
        WHERE r.app_id = $1 AND r.deployment_id = $2 AND r.scope = 'default'
          AND r.attempt_id = $3
          AND r.incident_repair_check IS NULL
          AND r.serving_verification ? 'staged_preview_check_id'
          AND r.serving_verification->'comparison_canary' IS NOT NULL
          AND $4 >= r.accepted_at
        ON CONFLICT (app_id, attempt_id) DO NOTHING
    $capture$, TG_TABLE_SCHEMA)
    USING NEW.app_id, NEW.id, NEW.stage_state->>'comparison_canary_attempt', finished, NEW.rollout_state;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER saved_preview_rollout_transition
AFTER UPDATE OF rollout_state, rollout_completed_at, rollout_aborted_at ON deployments
FOR EACH ROW WHEN (NEW.scope = 'default' AND NEW.stage_state ? 'comparison_canary_attempt' AND (
    (NEW.rollout_state = 'complete' AND NEW.rollout_completed_at IS NOT NULL AND
        (OLD.rollout_state IS DISTINCT FROM NEW.rollout_state OR OLD.rollout_completed_at IS DISTINCT FROM NEW.rollout_completed_at))
    OR (NEW.rollout_state = 'aborted' AND NEW.rollout_aborted_at IS NOT NULL AND
        (OLD.rollout_state IS DISTINCT FROM NEW.rollout_state OR OLD.rollout_aborted_at IS DISTINCT FROM NEW.rollout_aborted_at))
))
EXECUTE FUNCTION capture_saved_preview_rollout_transition();

-- Recover an existing attempt only when its exact terminal stage is still retained.
INSERT INTO saved_preview_rollout_transitions (app_id, attempt_id, finished_at, rollout_state)
SELECT r.app_id, r.attempt_id, terminal.finished_at, d.rollout_state
FROM deployment_promotion_receipts r
JOIN deployments d ON d.id = r.deployment_id AND d.app_id = r.app_id
CROSS JOIN LATERAL (SELECT CASE WHEN d.rollout_state = 'complete'
    THEN d.rollout_completed_at ELSE d.rollout_aborted_at END AS finished_at) terminal
WHERE r.scope = 'default' AND d.scope = 'default' AND d.rollout_state IN ('complete', 'aborted')
  AND d.stage_state->>'comparison_canary_attempt' = r.attempt_id
  AND r.incident_repair_check IS NULL
  AND r.serving_verification ? 'staged_preview_check_id'
  AND r.serving_verification->'comparison_canary' IS NOT NULL
  AND terminal.finished_at >= r.accepted_at
ON CONFLICT (app_id, attempt_id) DO NOTHING;

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER saved_preview_rollout_transition ON deployments;
DROP FUNCTION capture_saved_preview_rollout_transition();
DROP TABLE saved_preview_rollout_transitions;
