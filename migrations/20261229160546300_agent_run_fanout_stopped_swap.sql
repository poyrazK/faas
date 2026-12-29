-- filename: 20261229160546300_agent_run_fanout_stopped_swap.sql
-- migration-compat: expand

-- +goose Up
-- The CHECK of 20261229160546100 took over; the old one refuses 'stopped'.
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_fanout_members DROP CONSTRAINT IF EXISTS agent_run_fanout_members_verdict_check;

-- +goose Down
SET LOCAL lock_timeout = '5s';
UPDATE agent_run_fanout_members SET verdict = 'failed' WHERE verdict = 'stopped';
ALTER TABLE agent_run_fanout_members ADD CONSTRAINT agent_run_fanout_members_verdict_check
    CHECK (verdict IN ('passed', 'failed'));
