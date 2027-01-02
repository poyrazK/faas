-- filename: 20270102130000300_agent_context_run_pins.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 18: the package version a test run of a hosted
-- agent gets in its model calls.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_context_run_pins (
    run_id  uuid PRIMARY KEY REFERENCES agent_runs(id) ON DELETE CASCADE,
    package text NOT NULL CHECK (octet_length(package) BETWEEN 1 AND 63),
    version integer NOT NULL CHECK (version >= 1)
);
COMMENT ON TABLE agent_context_run_pins IS 'ADR-20261218233807 amendment 18: the package version outboundd puts into every model call of a test run, in place of the agent''s binding; apid writes it with the run.';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_run_pins;
