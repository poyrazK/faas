-- filename: 20261225232100300_agent_run_failure_explanations.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks agent_runs briefly. account_id has none: agent_runs
-- already cascades from accounts.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261224201600 step 2: the failure group an agent run explains. apid
-- writes the link in the admitting transaction. The run's inputs hold copies
-- of the samples' recorded content, so they are cleared once it has ended.
CREATE TABLE IF NOT EXISTS agent_run_failure_explanations (
    run_id         uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id     uuid NOT NULL,
    agent_id       uuid NOT NULL,
    group_id       text NOT NULL,
    version        integer NOT NULL,
    untrusted      boolean NOT NULL,
    had_content    boolean NOT NULL,
    inputs_cleared boolean NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_run_failure_explanations_group_idx ON agent_run_failure_explanations (agent_id, group_id, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_run_failure_explanations_account_idx ON agent_run_failure_explanations (account_id, created_at);
CREATE INDEX IF NOT EXISTS agent_run_failure_explanations_uncleared_idx ON agent_run_failure_explanations (created_at) WHERE NOT inputs_cleared;
COMMENT ON TABLE agent_run_failure_explanations IS
    'ADR-20261224201600: the group of failed runs an agent run explains.';
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_failure_explanations TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS agent_run_failure_explanations;
