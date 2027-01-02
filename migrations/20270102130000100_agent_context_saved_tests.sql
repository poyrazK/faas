-- filename: 20270102130000100_agent_context_saved_tests.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 18: a package's saved tests.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_context_saved_tests (
    package_id          uuid PRIMARY KEY REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    suite               jsonb NOT NULL CHECK (jsonb_typeof(suite) = 'object'),
    max_cost_millicents bigint NOT NULL CHECK (max_cost_millicents > 0),
    automatic_since     timestamptz,
    updated_at          timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE agent_context_saved_tests IS 'ADR-20261218233807 amendment 18: the suite saved for a package, and since when it runs on every suggested fix, proposal and pull request (null: only when asked); apid only.';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_saved_tests;
