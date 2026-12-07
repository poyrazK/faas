-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- The existing deployment trigger wakes the outbox for traffic and canary
-- changes. The proof can arrive after those writes and in another process.
-- +goose StatementBegin
DO $migration$ BEGIN
    IF to_regprocedure('enqueue_github_production_verification_check()') IS NULL THEN
CREATE FUNCTION enqueue_github_production_verification_check() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.scope <> 'default' OR NEW.serving_verification->'production' IS NULL THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.serving_verification->'production'
        IS NOT DISTINCT FROM OLD.serving_verification->'production' THEN
        RETURN NEW;
    END IF;

    INSERT INTO github_check_updates (deployment_id)
    SELECT d.id FROM deployments d
     WHERE d.id = NEW.deployment_id AND d.app_id = NEW.app_id AND d.scope = 'default'
       AND d.kind = 'github' AND coalesce(d.stage_state->>'staged_response_path', '') <> ''
    ON CONFLICT (deployment_id) DO UPDATE SET
      generation = github_check_updates.generation + 1,
      status = 'pending', attempts = 0, next_attempt_at = now(),
      last_error = '', processed_at = NULL, updated_at = now();
    RETURN NEW;
END;
$$;
    END IF;
END $migration$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER deployment_promotion_receipts_github_verification_check
    AFTER INSERT OR UPDATE OF serving_verification ON deployment_promotion_receipts
    FOR EACH ROW EXECUTE FUNCTION enqueue_github_production_verification_check();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER deployment_promotion_receipts_github_verification_check ON deployment_promotion_receipts;
DROP FUNCTION enqueue_github_production_verification_check();
