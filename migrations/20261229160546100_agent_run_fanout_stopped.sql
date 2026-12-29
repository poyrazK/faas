-- filename: 20261229160546100_agent_run_fanout_stopped.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261224162000 amendment 1: a candidate that already cost more than one
-- that passed is stopped, which is neither passed nor failed. This CHECK
-- replaces agent_run_fanout_members_verdict_check: 20261229160546200 validates
-- it and 20261229160546300 drops the old one.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
        WHERE conrelid = 'agent_run_fanout_members'::regclass AND conname = 'agent_run_fanout_members_verdict_values_check') THEN
        ALTER TABLE agent_run_fanout_members ADD CONSTRAINT agent_run_fanout_members_verdict_values_check
            CHECK (verdict IN ('passed', 'failed', 'stopped')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_fanout_members DROP CONSTRAINT IF EXISTS agent_run_fanout_members_verdict_values_check;
