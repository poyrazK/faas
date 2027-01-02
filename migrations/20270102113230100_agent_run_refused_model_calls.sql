-- filename: 20270102113230100_agent_run_refused_model_calls.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 11. Lets the timeline hold model_call_refused
-- events: the wider type CHECK is added NOT VALID under a new name and
-- validated before the old one goes. Every step commits on its own and is
-- guarded, so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_events'::regclass AND conname = 'agent_run_events_type_refused_check') THEN
  ALTER TABLE agent_run_events ADD CONSTRAINT agent_run_events_type_refused_check CHECK (type IN ('state', 'boot', 'cancel_requested', 'output',
    'tool_started', 'tool_finished', 'tool_refused', 'approval_requested', 'approval_closed', 'tainted', 'model_call', 'loop_detected',
    'model_call_refused')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE agent_run_events VALIDATE CONSTRAINT agent_run_events_type_refused_check;
ALTER TABLE agent_run_events DROP CONSTRAINT IF EXISTS agent_run_events_type_loops_check;
RESET lock_timeout;

-- +goose Down
-- The wider CHECK stays: events that use it may exist.
SELECT 1;
