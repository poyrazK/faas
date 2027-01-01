-- filename: 20270101115416100_agent_context_suggestions.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 15: suggested fixes. apid records a request
-- with the failures and unanswered questions it is about; outboundd asks the
-- account's model for fixes and stores them; apid turns each into a proposal
-- (agent_context_proposals) and starts its test.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_context_suggestions (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    package_id     uuid NOT NULL REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    base_version   integer NOT NULL CHECK (base_version >= 1),
    integration_id uuid NOT NULL,
    model          text NOT NULL CHECK (octet_length(model) BETWEEN 1 AND 256),
    fixes_max      integer NOT NULL CHECK (fixes_max BETWEEN 1 AND 5),
    test_samples   integer NOT NULL CHECK (test_samples BETWEEN 0 AND 20),
    failures       integer NOT NULL CHECK (failures >= 0),
    questions      integer NOT NULL CHECK (questions >= 0),
    evidence       jsonb NOT NULL CHECK (octet_length(evidence::text) <= 262144),
    drafts         jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(drafts) = 'array' AND octet_length(drafts::text) <= 131072),
    state          text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'answered', 'done', 'failed')),
    error_code     text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    claimed_until  timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    finished_at    timestamptz
);
CREATE INDEX IF NOT EXISTS agent_context_suggestions_account_idx ON agent_context_suggestions (account_id, created_at);
CREATE INDEX IF NOT EXISTS agent_context_suggestions_open_idx ON agent_context_suggestions (created_at) WHERE state IN ('pending', 'answered');
CREATE UNIQUE INDEX IF NOT EXISTS agent_context_suggestions_package_open_idx ON agent_context_suggestions (package_id) WHERE state IN ('pending', 'answered');
COMMENT ON TABLE agent_context_suggestions IS 'ADR-20261218233807 amendment 15: requests for suggested fixes. evidence holds outcome notes and questions until the request ends; apid writes, outboundd stores drafts.';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_suggestions;
