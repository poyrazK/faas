-- filename: 20270101114004123_sandbox_desktop_run_goal_reached.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261215080439 amendment 12: what the model said when it ended the run:
-- whether it reached the goal, and why not. NULL when it did not say. The run
-- event carries goal_reached, never the reason. The CHECK is NOT VALID; the
-- next migration validates it.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS goal_reached boolean;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS goal_problem text;
-- +goose StatementBegin
DO $goal$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_desktop_runs'::regclass AND conname = 'sandbox_desktop_runs_goal_problem_check') THEN
    ALTER TABLE sandbox_desktop_runs ADD CONSTRAINT sandbox_desktop_runs_goal_problem_check
      CHECK (goal_problem IS NULL OR (goal_reached IS FALSE AND octet_length(goal_problem) BETWEEN 1 AND 4000)) NOT VALID;
  END IF;
END
$goal$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_run_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.state NOT IN ('succeeded', 'failed', 'cancelled')
       OR OLD.state IN ('succeeded', 'failed', 'cancelled') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.run.finished', jsonb_build_object(
        'sandbox_id', NEW.session_id,
        'run_id', NEW.id,
        'state', NEW.state,
        'error_code', NEW.error_code,
        'goal_reached', NEW.goal_reached,
        'steps', NEW.steps,
        'result_url', '/v1/sandboxes/' || NEW.session_id::text || '/runs/' || NEW.id::text,
        'labels', (SELECT s.labels FROM sandbox_sessions s WHERE s.id = NEW.session_id)));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_run_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.state NOT IN ('succeeded', 'failed', 'cancelled')
       OR OLD.state IN ('succeeded', 'failed', 'cancelled') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.run.finished', jsonb_build_object(
        'sandbox_id', NEW.session_id,
        'run_id', NEW.id,
        'state', NEW.state,
        'error_code', NEW.error_code,
        'steps', NEW.steps,
        'result_url', '/v1/sandboxes/' || NEW.session_id::text || '/runs/' || NEW.id::text,
        'labels', (SELECT s.labels FROM sandbox_sessions s WHERE s.id = NEW.session_id)));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
ALTER TABLE sandbox_desktop_runs DROP CONSTRAINT IF EXISTS sandbox_desktop_runs_goal_problem_check;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS goal_problem;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS goal_reached;
