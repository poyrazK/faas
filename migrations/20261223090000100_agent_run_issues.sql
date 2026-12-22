-- filename: 20261223090000100_agent_run_issues.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys lock agent_runs, apps and app_issues briefly. account_id
-- has none: agent_runs already cascades from accounts.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261223090000: the issue an agent run explains. apid writes the link
-- in the admitting transaction. The link outlives its issue: a null issue_id
-- marks a run whose evidence and answer were erased.
CREATE TABLE IF NOT EXISTS agent_run_issues (
    run_id        uuid PRIMARY KEY REFERENCES agent_runs(id) ON DELETE CASCADE,
    account_id    uuid NOT NULL,
    app_id        uuid REFERENCES apps(id) ON DELETE SET NULL,
    issue_id      uuid REFERENCES app_issues(id) ON DELETE SET NULL,
    deployment_id uuid,
    created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_run_issues_issue_idx ON agent_run_issues (issue_id, created_at DESC) WHERE issue_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS agent_run_issues_account_idx ON agent_run_issues (account_id, created_at);
CREATE INDEX IF NOT EXISTS agent_run_issues_app_idx ON agent_run_issues (app_id);
CREATE INDEX IF NOT EXISTS agent_run_issues_retention_idx ON agent_run_issues (created_at) WHERE issue_id IS NOT NULL;
COMMENT ON TABLE agent_run_issues IS
    'ADR-20261223090000: the issue an agent run explains; a null issue_id means its evidence and answer were erased.';
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_issues TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS agent_run_issues;
