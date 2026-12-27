-- filename: 20261227200529100_agent_run_issue_fixes.sql
-- migration-compat: expand

-- +goose Up
-- The new columns lock the table briefly; they are added without rewriting it.
SET LOCAL lock_timeout = '5s';

-- ADR-20261226173000: a run linked to an issue explains it or fixes it. A fix
-- names the explanation it started from and, once someone asked for it, the
-- draft pull request that holds its changes.
ALTER TABLE agent_run_issues ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'explanation';
ALTER TABLE agent_run_issues ADD COLUMN IF NOT EXISTS explanation_run_id uuid;
ALTER TABLE agent_run_issues ADD COLUMN IF NOT EXISTS pull_request_number bigint;
ALTER TABLE agent_run_issues ADD COLUMN IF NOT EXISTS pull_request_url text;
-- Checked for new rows from here; the next migration validates the old ones.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_issues'::regclass AND conname = 'agent_run_issues_kind_check') THEN
        ALTER TABLE agent_run_issues ADD CONSTRAINT agent_run_issues_kind_check
            CHECK (kind IN ('explanation', 'fix')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_issues'::regclass AND conname = 'agent_run_issues_pull_request_check') THEN
        ALTER TABLE agent_run_issues ADD CONSTRAINT agent_run_issues_pull_request_check
            CHECK ((pull_request_number IS NULL) = (pull_request_url IS NULL)
                AND (pull_request_number IS NULL OR (kind = 'fix' AND pull_request_number > 0 AND char_length(pull_request_url) BETWEEN 1 AND 512))) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd
COMMENT ON COLUMN agent_run_issues.kind IS
    'ADR-20261226173000: whether the run explains the issue or fixes it.';
COMMENT ON COLUMN agent_run_issues.explanation_run_id IS
    'ADR-20261226173000: the explanation a fix started from.';

-- +goose Down
DELETE FROM agent_run_issues WHERE kind = 'fix';
ALTER TABLE agent_run_issues DROP COLUMN IF EXISTS pull_request_url;
ALTER TABLE agent_run_issues DROP COLUMN IF EXISTS pull_request_number;
ALTER TABLE agent_run_issues DROP COLUMN IF EXISTS explanation_run_id;
ALTER TABLE agent_run_issues DROP COLUMN IF EXISTS kind;
