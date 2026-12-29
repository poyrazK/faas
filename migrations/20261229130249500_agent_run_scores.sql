-- filename: 20261229130249500_agent_run_scores.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 7: people and programs score a run, and a web
-- page's visitor scores one with a short-lived token.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_run_scores (
    run_id     uuid NOT NULL REFERENCES agent_runs (id) ON DELETE CASCADE,
    name       text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    source     text NOT NULL CHECK (source IN ('api', 'user')),
    rater      text NOT NULL DEFAULT '' CHECK (char_length(rater) <= 128),
    account_id uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    value      double precision NOT NULL CHECK (value >= 0 AND value <= 1),
    comment    text NOT NULL DEFAULT '' CHECK (octet_length(comment) <= 4096),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, name, source, rater)
);
CREATE INDEX IF NOT EXISTS agent_run_scores_account_idx ON agent_run_scores (account_id, value);
CREATE INDEX IF NOT EXISTS agent_run_scores_comment_idx ON agent_run_scores (updated_at) WHERE comment <> '';
COMMENT ON TABLE agent_run_scores IS
    'ADR-20261222121500 amendment 7: scores of a run from 0 to 1. Comments are redacted and cleared after the plan''s output retention.';

-- A token lets its holder set one score of one run; only its hash is stored.
CREATE TABLE IF NOT EXISTS agent_run_score_tokens (
    token_hash      bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    run_id          uuid NOT NULL REFERENCES agent_runs (id) ON DELETE CASCADE,
    name            text NOT NULL CHECK (name ~ '^[a-z0-9][a-z0-9_-]{0,63}$'),
    rater           text NOT NULL CHECK (char_length(rater) BETWEEN 1 AND 128),
    allowed_origins text[] NOT NULL CHECK (cardinality(allowed_origins) BETWEEN 1 AND 10),
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS agent_run_score_tokens_run_idx ON agent_run_score_tokens (run_id);
CREATE INDEX IF NOT EXISTS agent_run_score_tokens_expiry_idx ON agent_run_score_tokens (expires_at);

-- +goose StatementBegin
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'faas_runtime') THEN
        GRANT SELECT, INSERT, UPDATE, DELETE ON agent_run_scores, agent_run_score_tokens TO faas_runtime;
    END IF;
END
$grants$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_run_score_tokens;
DROP TABLE IF EXISTS agent_run_scores;
