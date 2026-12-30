-- filename: 20261227163245100_agent_trace_destinations.sql
-- migration-compat: expand

-- ADR-20261222121500 amendment 4: an account's OpenTelemetry destinations for
-- its agent runs, and the finished runs waiting to be sent to each. apid
-- creates no destination until FAAS_AGENT_TELEMETRY is on, so until then the
-- trigger adds nothing. A destination names its credential, a value of one of
-- the account's secret groups, and never holds it.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_trace_destinations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    preset text DEFAULT ''::text NOT NULL,
    endpoint text NOT NULL,
    auth text DEFAULT 'none'::text NOT NULL,
    auth_header text DEFAULT ''::text NOT NULL,
    secret_group text DEFAULT ''::text NOT NULL,
    secret_key text DEFAULT ''::text NOT NULL,
    headers jsonb DEFAULT '{}'::jsonb NOT NULL,
    include_content boolean DEFAULT false NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    sent_total bigint DEFAULT 0 NOT NULL,
    dropped_total bigint DEFAULT 0 NOT NULL,
    lease_until timestamptz,
    next_attempt_at timestamptz DEFAULT now() NOT NULL,
    failing_since timestamptz,
    last_success_at timestamptz,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    UNIQUE (account_id, name),
    CONSTRAINT agent_trace_destinations_chk CHECK (
        name ~ '^[a-z0-9][a-z0-9-]{0,62}$'
        AND endpoint LIKE 'https://%' AND char_length(endpoint) <= 2048
        AND auth IN ('none', 'bearer', 'basic', 'header')
        AND (auth = 'header') = (auth_header <> '')
        AND (auth = 'none') = (secret_group = '') AND (secret_group = '') = (secret_key = '')
        AND jsonb_typeof(headers) = 'object'
        AND sent_total >= 0 AND dropped_total >= 0 AND char_length(last_error) <= 512)
);
CREATE TABLE IF NOT EXISTS agent_trace_exports (
    destination_id uuid NOT NULL REFERENCES agent_trace_destinations(id) ON DELETE CASCADE,
    run_id uuid NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    ready_at timestamptz NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    PRIMARY KEY (destination_id, run_id)
);
CREATE INDEX IF NOT EXISTS agent_trace_destinations_due_idx ON agent_trace_destinations (next_attempt_at) WHERE enabled;
CREATE INDEX IF NOT EXISTS agent_trace_exports_ready_idx ON agent_trace_exports (destination_id, ready_at);
CREATE INDEX IF NOT EXISTS agent_trace_exports_run_idx ON agent_trace_exports (run_id);
CREATE INDEX IF NOT EXISTS agent_trace_exports_created_idx ON agent_trace_exports (created_at);

-- +goose StatementBegin
-- Every writer that ends a run is covered here. The gateway's last events can
-- commit just after the run ends, so the run is ready some seconds later.
CREATE OR REPLACE FUNCTION queue_agent_trace_export() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog, pg_temp AS $$
BEGIN
    PERFORM set_config('search_path', format('pg_catalog, %I, pg_temp', TG_TABLE_SCHEMA), true);
    INSERT INTO agent_trace_exports (destination_id, run_id, ready_at)
    SELECT d.id, NEW.id, now() + interval '15 seconds'
      FROM agent_trace_destinations d
     WHERE d.account_id = NEW.account_id AND d.enabled
    ON CONFLICT DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER agent_runs_queue_trace_export AFTER UPDATE ON agent_runs
    FOR EACH ROW WHEN (NEW.finished_at IS NOT NULL AND OLD.finished_at IS NULL)
    EXECUTE FUNCTION queue_agent_trace_export();

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_trace_destinations, agent_trace_exports TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER agent_runs_queue_trace_export ON agent_runs;
DROP FUNCTION queue_agent_trace_export();
DROP TABLE agent_trace_exports;
DROP TABLE agent_trace_destinations;
