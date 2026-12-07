-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS deployment_check_policies (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    revision bigint NOT NULL CHECK (revision > 0),
    required_checks text[] NOT NULL CHECK (cardinality(required_checks) <= 4)
);

CREATE TABLE IF NOT EXISTS staged_deployment_policy_grants (
    deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
    run_id bigint NOT NULL CHECK (run_id > 0),
    run_attempt bigint NOT NULL CHECK (run_attempt > 0),
    job_id bigint NOT NULL CHECK (job_id > 0),
    token_digest text NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (deployment_id, run_id, run_attempt, job_id)
);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_staged_github_job() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    requirement jsonb;
    revision jsonb;
    policy deployment_check_policies%ROWTYPE;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        requirement := OLD.stage_state->'staged_github_check';
        IF requirement IS NOT NULL THEN
            NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb), '{staged_github_check}', requirement, true);
        END IF;
        IF OLD.stage_state ? 'staged_check_policy_revision' THEN
            NEW.stage_state := jsonb_set(coalesce(NEW.stage_state, '{}'::jsonb), '{staged_check_policy_revision}', OLD.stage_state->'staged_check_policy_revision', true);
        END IF;
        IF OLD.serving_ended_at IS NOT NULL OR (OLD.status = 'live' AND OLD.traffic_percent > 0) THEN
            RETURN NEW;
        END IF;
    ELSE
        requirement := NEW.stage_state->'staged_github_check';
    END IF;
    IF NEW.status <> 'live' OR NEW.traffic_percent <= 0 THEN
        RETURN NEW;
    END IF;
    IF NEW.kind = 'github' AND NEW.scope = 'default' THEN
        -- Policy edits and ordinary promotions take this same app lock.
        PERFORM 1 FROM apps WHERE id = NEW.app_id FOR UPDATE;
        SELECT * INTO policy FROM deployment_check_policies WHERE app_id = NEW.app_id;
        revision := coalesce(requirement #> '{policy,revision}', NEW.stage_state->'staged_check_policy_revision', '0'::jsonb);
        IF (requirement ? 'policy' OR cardinality(policy.required_checks) > 0
                OR coalesce(NEW.stage_state->>'staged_response_path', '') <> '')
            AND (revision IS DISTINCT FROM to_jsonb(coalesce(policy.revision, 0))
                OR (cardinality(policy.required_checks) > 0
                    AND requirement #> '{policy,required_checks}' IS DISTINCT FROM to_jsonb(policy.required_checks))) THEN
            RAISE EXCEPTION 'the staged deployment needs the current deployment check policy'
                USING ERRCODE = '23514', CONSTRAINT = 'deployment_check_policy_current';
        END IF;
    END IF;
    IF requirement IS NOT NULL
        AND current_setting('faas.staged_github_checked_deployment', true) IS DISTINCT FROM NEW.id::text THEN
        RAISE EXCEPTION 'the staged deployment needs a passing GitHub Actions job'
            USING ERRCODE = '23514', CONSTRAINT = 'deployment_staged_github_job_required';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION guard_staged_github_job() RETURNS trigger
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
-- +goose StatementEnd
DROP TABLE staged_deployment_policy_grants;
DROP TABLE deployment_check_policies;
