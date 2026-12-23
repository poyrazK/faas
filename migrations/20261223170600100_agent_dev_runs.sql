-- filename: 20261223170600100_agent_dev_runs.sql
-- migration-compat: expand

-- +goose Up
-- The new columns lock agents, agent_versions and agent_runs briefly.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261223120000 §7: working files uploaded for `gregale agent dev`.
-- apid is the only writer. account_id has no foreign key: a row must outlive
-- its account until the sweep has removed the stored archive.
CREATE TABLE IF NOT EXISTS agent_dev_sources (
    account_id   uuid NOT NULL,
    sha256       text NOT NULL,
    bytes        bigint NOT NULL,
    ready_at     timestamptz,
    last_used_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, sha256),
    CONSTRAINT agent_dev_sources_sha256_check CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    CONSTRAINT agent_dev_sources_bytes_check CHECK (bytes >= 1)
);
CREATE INDEX IF NOT EXISTS agent_dev_sources_used_idx ON agent_dev_sources (last_used_at);
COMMENT ON TABLE agent_dev_sources IS
    'ADR-20261223120000 §7: archives of working files for dev runs, removed 24 hours after their last use.';
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS source_sha256 text;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS source_bytes bigint;
-- +goose StatementEnd

-- +goose StatementBegin
-- §7: an agent made through the API that was handed to an app. Runs keep
-- adopted_version until a deployment made after adopted_at is released.
ALTER TABLE agents ADD COLUMN IF NOT EXISTS adopted_version integer;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS adopted_at timestamptz;

-- §5: the version's test cases, and their results per deployment. imaged
-- queues the cases of a candidate; apid runs them and records the results.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS tests jsonb NOT NULL DEFAULT '[]'::jsonb;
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
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_dev_sources, deployment_agent_tests TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS deployment_agent_tests;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS tests;
ALTER TABLE agents DROP COLUMN IF EXISTS adopted_at;
ALTER TABLE agents DROP COLUMN IF EXISTS adopted_version;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS source_bytes;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS source_sha256;
DROP TABLE IF EXISTS agent_dev_sources;
