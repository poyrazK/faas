-- filename: 20261229130249600_agent_external_traces.sql
-- migration-compat: expand
-- ADR-20261228150000: traces of agents that run outside Gregale, sent over
-- OpenTelemetry.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- One row per account that sent a trace or changed its setting. The counters
-- belong to usage_month and start again in the next one.
CREATE TABLE IF NOT EXISTS agent_trace_accounts (
    account_id     uuid PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    record_content boolean NOT NULL DEFAULT false,
    usage_month    date NOT NULL,
    spans          bigint NOT NULL DEFAULT 0 CHECK (spans >= 0),
    refused_spans  bigint NOT NULL DEFAULT 0 CHECK (refused_spans >= 0),
    content_bytes  bigint NOT NULL DEFAULT 0 CHECK (content_bytes >= 0)
);

-- trace_id holds the 16 bytes of the OpenTelemetry trace ID.
CREATE TABLE IF NOT EXISTS agent_traces (
    account_id    uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    trace_id      uuid NOT NULL,
    agent         text NOT NULL DEFAULT '' CHECK (octet_length(agent) <= 256),
    service       text NOT NULL DEFAULT '' CHECK (octet_length(service) <= 256),
    name          text NOT NULL DEFAULT '' CHECK (octet_length(name) <= 256),
    conversation  text NOT NULL DEFAULT '' CHECK (octet_length(conversation) <= 256),
    failed        boolean NOT NULL DEFAULT false,
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz NOT NULL,
    spans         integer NOT NULL DEFAULT 0,
    model_calls   integer NOT NULL DEFAULT 0,
    tool_calls    integer NOT NULL DEFAULT 0,
    errors        integer NOT NULL DEFAULT 0,
    input_tokens  bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    created_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, trace_id)
);
CREATE INDEX IF NOT EXISTS agent_traces_list_idx ON agent_traces (account_id, created_at DESC, trace_id DESC);
CREATE INDEX IF NOT EXISTS agent_traces_created_idx ON agent_traces (created_at);
COMMENT ON TABLE agent_traces IS
    'ADR-20261228150000: one trace of an agent that runs outside Gregale, with the sums of its spans. Kept for the plan''s output retention.';

CREATE TABLE IF NOT EXISTS agent_trace_spans (
    account_id    uuid NOT NULL,
    trace_id      uuid NOT NULL,
    span_id       text NOT NULL CHECK (span_id ~ '^[0-9a-f]{16}$'),
    parent_id     text NOT NULL DEFAULT '' CHECK (parent_id ~ '^([0-9a-f]{16})?$'),
    name          text NOT NULL CHECK (octet_length(name) <= 256),
    kind          text NOT NULL CHECK (kind IN ('agent', 'model', 'tool', 'step')),
    agent         text NOT NULL DEFAULT '' CHECK (octet_length(agent) <= 256),
    provider      text NOT NULL DEFAULT '' CHECK (octet_length(provider) <= 256),
    model         text NOT NULL DEFAULT '' CHECK (octet_length(model) <= 256),
    tool          text NOT NULL DEFAULT '' CHECK (octet_length(tool) <= 256),
    failed        boolean NOT NULL DEFAULT false,
    error_type    text NOT NULL DEFAULT '' CHECK (octet_length(error_type) <= 256),
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz NOT NULL,
    input_tokens  bigint NOT NULL DEFAULT 0,
    output_tokens bigint NOT NULL DEFAULT 0,
    cached_tokens bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (account_id, trace_id, span_id),
    FOREIGN KEY (account_id, trace_id) REFERENCES agent_traces (account_id, trace_id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS agent_trace_span_contents (
    account_id       uuid NOT NULL,
    trace_id         uuid NOT NULL,
    span_id          text NOT NULL,
    input            text NOT NULL DEFAULT '' CHECK (octet_length(input) <= 32768),
    input_truncated  boolean NOT NULL DEFAULT false,
    output           text NOT NULL DEFAULT '' CHECK (octet_length(output) <= 32768),
    output_truncated boolean NOT NULL DEFAULT false,
    error            text NOT NULL DEFAULT '' CHECK (octet_length(error) <= 32768),
    created_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, trace_id, span_id),
    FOREIGN KEY (account_id, trace_id, span_id) REFERENCES agent_trace_spans (account_id, trace_id, span_id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_trace_span_contents_created_idx ON agent_trace_span_contents (created_at);
COMMENT ON TABLE agent_trace_span_contents IS
    'ADR-20261228150000: what a span read and wrote, redacted, only while the account records content. Kept 7 days.';

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_trace_accounts, agent_traces, agent_trace_spans, agent_trace_span_contents TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_trace_span_contents;
DROP TABLE IF EXISTS agent_trace_spans;
DROP TABLE IF EXISTS agent_traces;
DROP TABLE IF EXISTS agent_trace_accounts;
