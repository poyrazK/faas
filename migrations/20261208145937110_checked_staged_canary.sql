-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_automation ADD COLUMN IF NOT EXISTS rollout text NOT NULL DEFAULT 'direct'
    CHECK (rollout IN ('direct', 'balanced'));

-- An already-started rollout keeps its immutable identity through stage
-- updates, including writes by an older worker during a rolling upgrade.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION preserve_automatic_staged_canary() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.stage_state ? 'automatic_staged_canary' THEN
        NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb),
            '{automatic_staged_canary}', OLD.stage_state->'automatic_staged_canary');
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER deployments_automatic_staged_canary_preserve
    BEFORE UPDATE OF stage_state ON deployments FOR EACH ROW
    WHEN (OLD.stage_state ? 'automatic_staged_canary')
    EXECUTE FUNCTION preserve_automatic_staged_canary();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION settle_automatic_staged_canary() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE marker jsonb := OLD.stage_state->'automatic_staged_canary';
BEGIN
    IF NEW.rollout_state = 'complete' AND NEW.status = 'live' AND NEW.traffic_percent = 100 THEN
        INSERT INTO deployment_promotion_receipts
          (app_id, attempt_id, request_hash, deployment_id, expected_serving_deployment_id,
           scope, project_id, environment_id, automatic)
        VALUES
          (NEW.app_id, marker->>'attempt_id', marker->>'request_hash', NEW.id,
           (marker->>'predecessor_id')::uuid::text, 'default', '', '', true);
        PERFORM pg_notify('deployment_changed', json_build_object(
            'kind', 'traffic', 'app_id', NEW.app_id, 'deployment_id', NEW.id, 'traffic_percent', 100)::text);
    ELSIF NEW.rollout_state = 'aborted' THEN
        UPDATE release_automation
           SET mode = 'paused', generation = generation + 1, deployment_id = NEW.id,
               phase = 'aborted', blocker = 'canary_aborted',
               message = 'The staged canary was aborted. Automatic promotion is paused.'
         WHERE app_id = NEW.app_id AND mode = 'enabled';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER deployments_automatic_staged_canary_settle
    AFTER UPDATE OF rollout_state ON deployments FOR EACH ROW
    WHEN (OLD.stage_state ? 'automatic_staged_canary' AND NEW.scope = 'default'
        AND OLD.canary_preset = 'balanced' AND OLD.canary_total_steps > 0
        AND OLD.rollout_state IN ('pending', 'rolling_out') AND NEW.rollout_state IN ('complete', 'aborted'))
    EXECUTE FUNCTION settle_automatic_staged_canary();

-- A worker from before this migration can still try the direct cutover.
-- Refuse that automatic receipt when the app now requires a canary.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_automatic_staged_canary_receipt() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM release_automation p JOIN deployments d ON d.app_id = p.app_id
         WHERE p.app_id = NEW.app_id AND p.mode = 'enabled' AND p.rollout = 'balanced'
           AND d.id = NEW.deployment_id AND NOT (d.stage_state ? 'automatic_staged_canary')
    ) THEN
        RAISE EXCEPTION 'automatic promotion requires the staged canary'
            USING ERRCODE = '23514', CONSTRAINT = 'automatic_staged_canary_required';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER deployment_promotion_receipts_staged_canary_guard
    BEFORE INSERT ON deployment_promotion_receipts FOR EACH ROW
    WHEN (NEW.automatic) EXECUTE FUNCTION guard_automatic_staged_canary_receipt();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER deployment_promotion_receipts_staged_canary_guard ON deployment_promotion_receipts;
DROP FUNCTION guard_automatic_staged_canary_receipt();
DROP TRIGGER deployments_automatic_staged_canary_settle ON deployments;
DROP FUNCTION settle_automatic_staged_canary();
DROP TRIGGER deployments_automatic_staged_canary_preserve ON deployments;
DROP FUNCTION preserve_automatic_staged_canary();
ALTER TABLE release_automation DROP COLUMN rollout;
