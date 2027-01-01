-- filename: 20270101083928100_web_agent_tests.sql
-- migration-compat: expand
-- ADR-20261223163000 decision 16: questions an agent is asked with changed
-- settings before visitors get them.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE web_agents ADD COLUMN IF NOT EXISTS tests jsonb NOT NULL DEFAULT '[]';

-- One run of an agent's tests. settings are the ones it tests, made from
-- those of revision. results maps a test's position to its outcome. url is the
-- agent's own address and invocation_id what woke it. active_at is when it
-- was last heard of.
CREATE TABLE IF NOT EXISTS web_agent_test_runs (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    app_id             uuid NOT NULL REFERENCES web_agents (app_id) ON DELETE CASCADE,
    state              text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'passed', 'failed', 'error')),
    revision           bigint NOT NULL CHECK (revision >= 1),
    settings           jsonb NOT NULL CHECK (jsonb_typeof(settings) = 'object' AND octet_length(settings::text) <= 400000),
    tests              jsonb NOT NULL CHECK (jsonb_typeof(tests) = 'array' AND octet_length(tests::text) <= 400000),
    results            jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(results) = 'object' AND octet_length(results::text) <= 2000000),
    url                text NOT NULL CHECK (octet_length(url) <= 2048),
    publish            boolean NOT NULL DEFAULT false,
    published_revision bigint,
    invocation_id      text NOT NULL DEFAULT '' CHECK (octet_length(invocation_id) <= 128),
    detail             text NOT NULL DEFAULT '' CHECK (octet_length(detail) <= 2000),
    created_at         timestamptz NOT NULL DEFAULT now(),
    active_at          timestamptz NOT NULL DEFAULT now(),
    finished_at        timestamptz
);
CREATE INDEX IF NOT EXISTS web_agent_test_runs_by_app ON web_agent_test_runs (app_id, created_at DESC);
-- One run at a time for each agent.
CREATE UNIQUE INDEX IF NOT EXISTS web_agent_test_runs_active ON web_agent_test_runs (app_id) WHERE state IN ('queued', 'running');

-- +goose Down
DROP TABLE IF EXISTS web_agent_test_runs;
ALTER TABLE web_agents DROP COLUMN IF EXISTS tests;
