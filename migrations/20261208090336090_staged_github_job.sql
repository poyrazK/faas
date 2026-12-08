-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Keep the admission requirement through stage updates from older workers
-- and require the traffic transaction to authorize the first live weight.
-- +goose StatementBegin
DO $migration$ BEGIN
    IF to_regprocedure('guard_staged_github_job()') IS NULL THEN
CREATE FUNCTION guard_staged_github_job() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE requirement jsonb;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        requirement := OLD.stage_state->'staged_github_check';
        IF requirement IS NULL THEN
            RETURN NEW;
        END IF;
        NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb), '{staged_github_check}', requirement, true);
        IF OLD.serving_ended_at IS NOT NULL OR (OLD.status = 'live' AND OLD.traffic_percent > 0) THEN
            RETURN NEW;
        END IF;
    ELSE
        requirement := NEW.stage_state->'staged_github_check';
    END IF;
    IF requirement IS NOT NULL AND NEW.status = 'live' AND NEW.traffic_percent > 0
        AND current_setting('faas.staged_github_checked_deployment', true) IS DISTINCT FROM NEW.id::text THEN
        RAISE EXCEPTION 'the staged deployment needs a passing GitHub Actions job'
            USING ERRCODE = '23514', CONSTRAINT = 'deployment_staged_github_job_required';
    END IF;
    RETURN NEW;
END;
$$;
    END IF;
END $migration$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER deployments_staged_github_job
BEFORE INSERT OR UPDATE OF status, traffic_percent, stage_state ON deployments
FOR EACH ROW EXECUTE FUNCTION guard_staged_github_job();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS deployments_staged_github_job ON deployments;
DROP FUNCTION IF EXISTS guard_staged_github_job();
