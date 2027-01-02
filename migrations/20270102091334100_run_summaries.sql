-- filename: 20270102091334100_run_summaries.sql
-- migration-compat: expand
-- ADR-20270101112000: one summary of every ended agent run, sandbox, sandbox
-- job and outside trace.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS run_summaries (
    account_id          uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    kind                text NOT NULL CHECK (kind IN ('agent_run', 'sandbox', 'sandbox_job', 'agent_trace')),
    source_id           uuid NOT NULL,
    tenant_id           uuid,
    agent_id            uuid,
    parent_run_id       uuid,
    name                text NOT NULL DEFAULT '' CHECK (octet_length(name) <= 256),
    agent_version       integer,
    harness             text NOT NULL DEFAULT '' CHECK (octet_length(harness) <= 256),
    started_at          timestamptz NOT NULL,
    ended_at            timestamptz NOT NULL,
    result              text NOT NULL CHECK (result IN ('succeeded', 'failed', 'stopped', 'unknown')),
    failure_reason      text CHECK (failure_reason IN ('timeout', 'out_of_memory', 'missing_dependency', 'command', 'setup', 'check', 'limit', 'platform', 'other')),
    end_code            text NOT NULL DEFAULT '' CHECK (octet_length(end_code) <= 128),
    exit_code           integer,
    ram_mb              integer,
    peak_memory_mb      bigint,
    measured_ms         bigint,
    paused_ms           bigint,
    boot_ms             integer,
    model_calls         bigint,
    tool_calls          integer,
    ai_spend_millicents bigint,
    input_tokens        bigint,
    output_tokens       bigint,
    hosts               text[] NOT NULL DEFAULT '{}' CHECK (cardinality(hosts) <= 100),
    hosts_reached       integer,
    hosts_refused       integer,
    created_at          timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, kind, source_id),
    CHECK ((result = 'failed') = (failure_reason IS NOT NULL)),
    FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants (account_id, id) ON DELETE CASCADE,
    FOREIGN KEY (account_id, agent_id) REFERENCES agents (account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS run_summaries_list_idx ON run_summaries (account_id, ended_at DESC, source_id DESC);
CREATE INDEX IF NOT EXISTS run_summaries_ended_idx ON run_summaries (ended_at);
CREATE INDEX IF NOT EXISTS run_summaries_tenant_idx ON run_summaries (account_id, tenant_id) WHERE tenant_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS run_summaries_agent_idx ON run_summaries (account_id, agent_id) WHERE agent_id IS NOT NULL;
COMMENT ON TABLE run_summaries IS
    'ADR-20270101112000: one row per ended run, without prompts, commands or output. Kept for the plan''s log retention. Never read for another account.';

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON run_summaries TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS run_summaries;
