-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Requeue earlier comparison checks only when upgrading the production check
-- trigger. Its new definition and this backfill commit in the same transaction.
-- +goose StatementBegin
DO $$
BEGIN
    IF strpos(pg_get_functiondef('enqueue_github_production_verification_check()'::regprocedure), 'from_comparison') = 0 THEN
        INSERT INTO github_check_updates (deployment_id)
        SELECT DISTINCT d.id
        FROM deployment_promotion_receipts r
        JOIN deployments d ON d.id = r.deployment_id AND d.app_id = r.app_id AND d.scope = r.scope
        WHERE r.scope = 'default'
          AND r.incident_repair_check #>> '{target,from_comparison}' IS NOT NULL
          AND d.kind = 'github' AND coalesce(d.stage_state->>'staged_response_path', '') <> ''
        ON CONFLICT (deployment_id) DO UPDATE SET
            generation = github_check_updates.generation + 1,
            status = 'pending', attempts = 0, next_attempt_at = now(),
            last_error = '', processed_at = NULL, updated_at = now();
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_github_production_verification_check() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    comparison_id text := NEW.incident_repair_check #>> '{target,from_comparison}';
BEGIN
    IF NEW.scope <> 'default' OR (
        NEW.serving_verification->'production' IS NULL
        AND (comparison_id IS NULL OR (
            NEW.serving_verification->'repairs'->comparison_id IS NULL
            AND NEW.serving_verification->'comparison_canary' IS NULL
        ))
    ) THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.serving_verification->'production'
        IS NOT DISTINCT FROM OLD.serving_verification->'production'
        AND (comparison_id IS NULL OR (
            NEW.serving_verification->'repairs'->comparison_id IS NOT DISTINCT FROM OLD.serving_verification->'repairs'->comparison_id
            AND NEW.serving_verification->'comparison_canary' IS NOT DISTINCT FROM OLD.serving_verification->'comparison_canary'
        ))
    THEN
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
-- +goose StatementEnd


-- +goose Down
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION enqueue_github_production_verification_check() RETURNS trigger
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
-- +goose StatementEnd
