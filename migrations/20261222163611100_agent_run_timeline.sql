-- filename: 20261222163611100_agent_run_timeline.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys and triggers lock accounts and agent_runs briefly.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261222121500: one ordered history per agent run. agentd, outboundd
-- and the triggers below write it; apid reads it. The timeline row's lock
-- orders the writers, so seq has no gaps and commits in order.
CREATE TABLE IF NOT EXISTS agent_run_timelines (
    run_id      uuid PRIMARY KEY REFERENCES agent_runs(id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    last_seq    bigint NOT NULL DEFAULT 0 CHECK (last_seq >= 0),
    dropped     bigint NOT NULL DEFAULT 0 CHECK (dropped >= 0),
    finished_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_run_timelines_finished_idx ON agent_run_timelines (finished_at) WHERE finished_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_run_timelines_account_idx ON agent_run_timelines (account_id);

CREATE TABLE IF NOT EXISTS agent_run_events (
    run_id     uuid NOT NULL REFERENCES agent_run_timelines(run_id) ON DELETE CASCADE,
    seq        bigint NOT NULL CHECK (seq >= 1),
    type       text NOT NULL CHECK (type IN ('state', 'boot', 'cancel_requested', 'output', 'tool_started', 'tool_finished',
                   'tool_refused', 'approval_requested', 'approval_closed', 'tainted', 'model_call')),
    data       jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(data) = 'object' AND octet_length(data::text) <= 4096),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (run_id, seq)
);
COMMENT ON TABLE agent_run_events IS
    'ADR-20261222121500: append-only metadata of an agent run; never a prompt, tool arguments, a result or output text.';
COMMENT ON COLUMN agent_run_timelines.dropped IS
    'ADR-20261222121500: events refused because the timeline was full.';
-- +goose StatementEnd

-- +goose StatementBegin
-- Appends one event and returns its seq, or null when the timeline already
-- holds p_max events (null p_max: no cap). A timeline created for a run that
-- has already ended takes its end, so retention still finds it.
CREATE OR REPLACE FUNCTION append_agent_run_event(p_run uuid, p_account uuid, p_type text, p_data jsonb, p_max bigint)
RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE v_seq bigint;
BEGIN
    INSERT INTO agent_run_timelines (run_id, account_id, finished_at)
    SELECT r.id, r.account_id, r.finished_at FROM agent_runs r WHERE r.id = p_run AND r.account_id = p_account
    ON CONFLICT (run_id) DO NOTHING;
    UPDATE agent_run_timelines SET last_seq = last_seq + 1
     WHERE run_id = p_run AND account_id = p_account AND (p_max IS NULL OR last_seq < p_max)
     RETURNING last_seq INTO v_seq;
    IF v_seq IS NULL THEN
        UPDATE agent_run_timelines SET dropped = dropped + 1 WHERE run_id = p_run AND account_id = p_account;
        RETURN NULL;
    END IF;
    INSERT INTO agent_run_events (run_id, seq, type, data) VALUES (p_run, v_seq, p_type, p_data);
    RETURN v_seq;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Every writer of agent_runs is covered here, whatever its release. A run
-- that goes back to the queue records nothing, and only its first start is
-- recorded, so a run that cannot be placed does not fill its timeline.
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

DROP TRIGGER IF EXISTS agent_runs_record_insert ON agent_runs;
CREATE TRIGGER agent_runs_record_insert AFTER INSERT ON agent_runs
    FOR EACH ROW EXECUTE FUNCTION record_agent_run_change();
DROP TRIGGER IF EXISTS agent_runs_record_change ON agent_runs;
CREATE TRIGGER agent_runs_record_change AFTER UPDATE ON agent_runs
    FOR EACH ROW WHEN (OLD.state IS DISTINCT FROM NEW.state OR OLD.boot_ms IS DISTINCT FROM NEW.boot_ms
        OR OLD.cancel_requested_at IS DISTINCT FROM NEW.cancel_requested_at)
    EXECUTE FUNCTION record_agent_run_change();

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_timelines, agent_run_events TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS agent_runs_record_change ON agent_runs;
DROP TRIGGER IF EXISTS agent_runs_record_insert ON agent_runs;
DROP FUNCTION IF EXISTS record_agent_run_change();
DROP FUNCTION IF EXISTS append_agent_run_event(uuid, uuid, text, jsonb, bigint);
DROP TABLE IF EXISTS agent_run_events;
DROP TABLE IF EXISTS agent_run_timelines;
