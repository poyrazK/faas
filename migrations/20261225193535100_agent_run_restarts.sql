-- filename: 20261225193535100_agent_run_restarts.sql
-- migration-compat: expand

-- +goose Up
-- The new columns lock their tables briefly; a constant or no default adds
-- them without rewriting the table.
SET LOCAL lock_timeout = '5s';

-- ADR-20261224110000: agentd restarts a lost run only when every counted
-- tool call only read and nothing else marked it as acting. A release that
-- counts tool_calls alone leaves safe_tool_calls behind, so such a run fails
-- instead of restarting.
ALTER TABLE agent_run_capability_summaries
    ADD COLUMN IF NOT EXISTS safe_tool_calls integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS acted_at timestamptz;
-- A workflow step's run restarts only when a whole attempt still fits in the
-- step's wait. A run an older schedd admitted has no end here and fails.
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS workflow_wait_until timestamptz;
COMMENT ON COLUMN agent_runs.workflow_wait_until IS
    'ADR-20261224110000: when the workflow step that started this run stops waiting for it.';
COMMENT ON COLUMN agent_run_capability_summaries.safe_tool_calls IS
    'ADR-20261224110000: the tool_calls that could only read, or never ran.';
COMMENT ON COLUMN agent_run_capability_summaries.acted_at IS
    'ADR-20261224110000: when a model call of the run first could have acted at the provider.';

-- +goose StatementBegin
-- As in 20261222163611100, except that each attempt's first start is
-- recorded, with its number after the first. agentd records the restart
-- itself, with its reason.
CREATE OR REPLACE FUNCTION record_agent_run_change() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    PERFORM set_config('search_path', format('pg_catalog, %I, pg_temp', TG_TABLE_SCHEMA), true);
    IF TG_OP = 'INSERT' THEN
        PERFORM append_agent_run_event(NEW.id, NEW.account_id, 'state', jsonb_build_object('state', NEW.state), NULL);
        RETURN NULL;
    END IF;
    IF NEW.cancel_requested_at IS NOT NULL AND OLD.cancel_requested_at IS NULL THEN
        PERFORM append_agent_run_event(NEW.id, NEW.account_id, 'cancel_requested', '{}'::jsonb, NULL);
    END IF;
    IF NEW.boot_ms IS NOT NULL AND NEW.boot_ms IS DISTINCT FROM OLD.boot_ms THEN
        PERFORM append_agent_run_event(NEW.id, NEW.account_id, 'boot', jsonb_build_object('boot_ms', NEW.boot_ms), NULL);
    END IF;
    IF NEW.state IS DISTINCT FROM OLD.state AND NEW.state <> 'queued'
       AND NOT (NEW.state = 'starting' AND EXISTS (SELECT 1 FROM agent_run_events e
                 WHERE e.run_id = NEW.id AND e.type = 'state' AND e.data ->> 'state' = 'starting'
                   AND coalesce((e.data ->> 'attempt')::integer, 1) = NEW.attempt)) THEN
        PERFORM append_agent_run_event(NEW.id, NEW.account_id, 'state', jsonb_strip_nulls(jsonb_build_object(
            'state', NEW.state, 'outcome_code', NEW.outcome_code, 'exit_code', NEW.exit_code,
            'attempt', CASE WHEN NEW.state = 'starting' AND NEW.attempt > 1 THEN NEW.attempt END)), NULL);
    END IF;
    IF NEW.finished_at IS NOT NULL AND OLD.finished_at IS NULL THEN
        UPDATE agent_run_timelines SET finished_at = NEW.finished_at WHERE run_id = NEW.id;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION record_agent_run_change() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    PERFORM set_config('search_path', format('pg_catalog, %I, pg_temp', TG_TABLE_SCHEMA), true);
    IF TG_OP = 'INSERT' THEN
        PERFORM append_agent_run_event(NEW.id, NEW.account_id, 'state', jsonb_build_object('state', NEW.state), NULL);
        RETURN NULL;
    END IF;
    IF NEW.cancel_requested_at IS NOT NULL AND OLD.cancel_requested_at IS NULL THEN
        PERFORM append_agent_run_event(NEW.id, NEW.account_id, 'cancel_requested', '{}'::jsonb, NULL);
    END IF;
    IF NEW.boot_ms IS NOT NULL AND NEW.boot_ms IS DISTINCT FROM OLD.boot_ms THEN
        PERFORM append_agent_run_event(NEW.id, NEW.account_id, 'boot', jsonb_build_object('boot_ms', NEW.boot_ms), NULL);
    END IF;
    IF NEW.state IS DISTINCT FROM OLD.state AND NEW.state <> 'queued'
       AND NOT (NEW.state = 'starting' AND EXISTS (SELECT 1 FROM agent_run_events e
                 WHERE e.run_id = NEW.id AND e.type = 'state' AND e.data ->> 'state' = 'starting')) THEN
        PERFORM append_agent_run_event(NEW.id, NEW.account_id, 'state', jsonb_strip_nulls(jsonb_build_object(
            'state', NEW.state, 'outcome_code', NEW.outcome_code, 'exit_code', NEW.exit_code)), NULL);
    END IF;
    IF NEW.finished_at IS NOT NULL AND OLD.finished_at IS NULL THEN
        UPDATE agent_run_timelines SET finished_at = NEW.finished_at WHERE run_id = NEW.id;
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
ALTER TABLE agent_runs DROP COLUMN IF EXISTS workflow_wait_until;
ALTER TABLE agent_run_capability_summaries DROP COLUMN IF EXISTS acted_at, DROP COLUMN IF EXISTS safe_tool_calls;
