-- filename: 20261229101647100_agent_tool_rules.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261228090000: what one run has used of each tool that its version
-- limits. outboundd adds to a row before the call runs, so calls made at the
-- same time cannot pass a limit together. A restart of the run keeps it.
CREATE TABLE IF NOT EXISTS agent_run_tool_usage (
    run_id      uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tool        text NOT NULL CHECK (char_length(tool) BETWEEN 1 AND 200),
    calls       integer NOT NULL DEFAULT 0 CHECK (calls >= 0),
    amount      numeric NOT NULL DEFAULT 0 CHECK (amount >= 0),
    PRIMARY KEY (run_id, tool)
);
CREATE INDEX IF NOT EXISTS agent_run_tool_usage_account_idx ON agent_run_tool_usage (account_id);
COMMENT ON TABLE agent_run_tool_usage IS
    'ADR-20261228090000: a run''s calls of each limited tool, and the sum of the argument its limit adds up.';

ALTER TABLE agent_run_approvals ADD COLUMN IF NOT EXISTS detail text NOT NULL DEFAULT '';
COMMENT ON COLUMN agent_run_approvals.detail IS
    'ADR-20261228090000: what the rule or the limit that holds the call says; the version''s author wrote it.';

-- The next migration validates the wider CHECK and drops the narrower one.
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_approvals'::regclass
                    AND conname = 'agent_run_approvals_reason_v2_check') THEN
    ALTER TABLE agent_run_approvals ADD CONSTRAINT agent_run_approvals_reason_v2_check
      CHECK (reason IN ('policy', 'taint', 'rule', 'limit')) NOT VALID;
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
UPDATE agent_run_approvals SET reason = 'policy' WHERE reason IN ('rule', 'limit');
ALTER TABLE agent_run_approvals DROP CONSTRAINT IF EXISTS agent_run_approvals_reason_v2_check;
ALTER TABLE agent_run_approvals DROP COLUMN IF EXISTS detail;
DROP TABLE IF EXISTS agent_run_tool_usage;
