-- filename: 20261223170600150_agent_release_tests.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys lock deployments, agents and agent_runs briefly.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261223120000 §5: a deployment's test cases and their results. imaged
-- queues the cases of a candidate; apid runs them and records the results.
CREATE TABLE IF NOT EXISTS deployment_agent_tests (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    deployment_id uuid NOT NULL REFERENCES deployments (id) ON DELETE CASCADE,
    account_id    uuid NOT NULL,
    agent_id      uuid NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    agent_version integer NOT NULL,
    agent_name    text NOT NULL,
    case_name     text NOT NULL,
    advisory      boolean NOT NULL DEFAULT false,
    state         text NOT NULL DEFAULT 'pending',
    attempt       integer NOT NULL DEFAULT 0,
    run_id        uuid REFERENCES agent_runs (id) ON DELETE SET NULL,
    detail        text,
    next_check_at timestamptz NOT NULL DEFAULT now(),
    created_at    timestamptz NOT NULL DEFAULT now(),
    finished_at   timestamptz,
    CONSTRAINT deployment_agent_tests_case_key UNIQUE (deployment_id, agent_id, case_name),
    CONSTRAINT deployment_agent_tests_state_check CHECK (state IN ('pending', 'running', 'passed', 'failed', 'unavailable')),
    CONSTRAINT deployment_agent_tests_attempt_check CHECK (attempt >= 0),
    CONSTRAINT deployment_agent_tests_detail_check CHECK (detail IS NULL OR char_length(detail) <= 2048),
    CONSTRAINT deployment_agent_tests_finished_check CHECK ((finished_at IS NOT NULL) = (state IN ('passed', 'failed', 'unavailable')))
);
CREATE INDEX IF NOT EXISTS deployment_agent_tests_due_idx ON deployment_agent_tests (next_check_at)
    WHERE state IN ('pending', 'running');
CREATE INDEX IF NOT EXISTS deployment_agent_tests_result_idx ON deployment_agent_tests (agent_id, agent_version, case_name)
    WHERE finished_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS deployment_agent_tests_run_idx ON deployment_agent_tests (run_id) WHERE run_id IS NOT NULL;
COMMENT ON TABLE deployment_agent_tests IS
    'ADR-20261223120000 §5: test cases of the agent versions a deployment pins; they gate its activation.';
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON deployment_agent_tests TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS deployment_agent_tests;
