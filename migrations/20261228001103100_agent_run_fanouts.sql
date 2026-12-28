-- filename: 20261228001103100_agent_run_fanouts.sql
-- migration-compat: expand

-- +goose Up
-- The new column and the foreign keys lock agent_versions and agent_runs
-- briefly; a nullable column adds without rewriting the table.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
-- ADR-20261224162000: how a version's runs fan out; null runs once.
-- 20261228001103200 validates the CHECK.
ALTER TABLE agent_versions ADD COLUMN IF NOT EXISTS fanout jsonb;
DO $check$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass
                   AND conname = 'agent_versions_fanout_check') THEN
        ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_fanout_check
            CHECK (fanout IS NULL OR jsonb_typeof(fanout) = 'object') NOT VALID;
    END IF;
END
$check$;

-- A run that fans out has no VM of its own: agentd scores its member runs
-- and gives it the winner's outputs.
CREATE TABLE IF NOT EXISTS agent_run_fanouts (
    run_id               uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id           uuid NOT NULL,
    spec                 jsonb NOT NULL CHECK (jsonb_typeof(spec) = 'object'),
    ai_budget_millicents bigint CHECK (ai_budget_millicents > 0),
    winner_run_id        uuid,
    picked_by            text CHECK (picked_by IN ('only', 'first', 'cheapest', 'judge')),
    reason               text CHECK (char_length(reason) <= 2048),
    created_at           timestamptz NOT NULL DEFAULT now(),
    decided_at           timestamptz,
    workflow_event       text,
    CONSTRAINT agent_run_fanouts_winner_check CHECK ((winner_run_id IS NULL) = (picked_by IS NULL)),
    CONSTRAINT agent_run_fanouts_decided_check CHECK (winner_run_id IS NULL OR decided_at IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS agent_run_fanouts_open_idx ON agent_run_fanouts (created_at) WHERE decided_at IS NULL;
-- schedd asks by the event a workflow step waits for whether its run fans out.
CREATE INDEX IF NOT EXISTS agent_run_fanouts_workflow_idx ON agent_run_fanouts (workflow_event) WHERE workflow_event IS NOT NULL;
COMMENT ON TABLE agent_run_fanouts IS
    'ADR-20261224162000: runs that fan out into member runs, and the member that won.';

CREATE TABLE IF NOT EXISTS agent_run_fanout_members (
    run_id        uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    fanout_run_id uuid NOT NULL REFERENCES agent_run_fanouts (run_id) ON DELETE CASCADE,
    account_id    uuid NOT NULL,
    role          text NOT NULL CHECK (role IN ('candidate', 'test', 'judge')),
    ordinal       smallint NOT NULL CHECK (ordinal >= 0),
    verdict       text CHECK (verdict IN ('passed', 'failed')),
    reason        text CHECK (char_length(reason) <= 2048),
    CONSTRAINT agent_run_fanout_members_key UNIQUE (fanout_run_id, role, ordinal),
    CONSTRAINT agent_run_fanout_members_verdict_role_check CHECK (verdict IS NULL OR role = 'candidate')
);
COMMENT ON TABLE agent_run_fanout_members IS
    'ADR-20261224162000: the runs of a fan-out. A test run has the ordinal of the candidate it tests.';

-- What a run does differently from its version.
CREATE TABLE IF NOT EXISTS agent_run_overrides (
    run_id         uuid PRIMARY KEY REFERENCES agent_runs (id) ON DELETE CASCADE,
    account_id     uuid NOT NULL,
    harness_preset text CHECK (harness_preset IN ('codex', 'opencode', 'claude-code')),
    test_command   text CHECK (octet_length(test_command) BETWEEN 1 AND 4096),
    keep_workspace boolean NOT NULL DEFAULT false,
    models_only    boolean NOT NULL DEFAULT false
);
COMMENT ON TABLE agent_run_overrides IS
    'ADR-20261224162000: a run on another preset than its version, a run of a test command (no models, no tools), or a judge (models only).';
-- +goose StatementEnd

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_fanouts, agent_run_fanout_members, agent_run_overrides TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS agent_run_overrides;
DROP TABLE IF EXISTS agent_run_fanout_members;
DROP TABLE IF EXISTS agent_run_fanouts;
ALTER TABLE agent_versions DROP COLUMN IF EXISTS fanout;
