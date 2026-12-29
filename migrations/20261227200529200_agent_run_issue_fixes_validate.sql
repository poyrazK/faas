-- filename: 20261227200529200_agent_run_issue_fixes_validate.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261226173000: checks the rows from before the constraints. VALIDATE
-- lets reads and writes go on.
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_run_issues VALIDATE CONSTRAINT agent_run_issues_kind_check;
ALTER TABLE agent_run_issues VALIDATE CONSTRAINT agent_run_issues_pull_request_check;

-- +goose Down
SELECT 1;
