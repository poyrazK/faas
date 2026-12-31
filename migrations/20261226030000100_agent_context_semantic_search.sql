-- filename: 20261226030000100_agent_context_semantic_search.sql
-- migration-compat: expand
-- ADR-20261218233807 amendment 13: search by meaning. A package names the
-- account's AI integration and embedding model that searches of it use. An
-- embedding is keyed by its text's digest, so a file that is in many
-- versions is embedded once. apid writes both tables' requests; outboundd
-- claims embeddings and writes the vectors.

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_context_semantic_search (
    package_id     uuid PRIMARY KEY REFERENCES agent_context_packages(id) ON DELETE CASCADE,
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    integration_id uuid NOT NULL REFERENCES outbound_integrations(id) ON DELETE CASCADE,
    model          text NOT NULL CHECK (octet_length(model) BETWEEN 1 AND 128),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_context_semantic_search_account_idx ON agent_context_semantic_search (account_id);
CREATE INDEX IF NOT EXISTS agent_context_semantic_search_integration_idx ON agent_context_semantic_search (integration_id);

CREATE TABLE IF NOT EXISTS agent_context_embeddings (
    integration_id uuid NOT NULL REFERENCES outbound_integrations(id) ON DELETE CASCADE,
    model          text NOT NULL CHECK (octet_length(model) BETWEEN 1 AND 128),
    kind           text NOT NULL CHECK (kind IN ('file', 'query')),
    sha256         text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    query          text NOT NULL DEFAULT '' CHECK (octet_length(query) <= 1024),
    state          text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done', 'failed')),
    attempts       integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    claimed_until  timestamptz,
    error_code     text NOT NULL DEFAULT '' CHECK (octet_length(error_code) <= 64),
    dimensions     integer NOT NULL DEFAULT 0 CHECK (dimensions >= 0),
    lines          integer[] NOT NULL DEFAULT '{}',
    vectors        bytea NOT NULL DEFAULT ''::bytea CHECK (octet_length(vectors) <= 33554432),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    used_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (integration_id, model, kind, sha256),
    CHECK (state <> 'done' OR query = '')
);
CREATE INDEX IF NOT EXISTS agent_context_embeddings_account_idx ON agent_context_embeddings (account_id);
CREATE INDEX IF NOT EXISTS agent_context_embeddings_pending_idx ON agent_context_embeddings (kind, attempts, updated_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS agent_context_embeddings_used_idx ON agent_context_embeddings (used_at);
COMMENT ON TABLE agent_context_embeddings IS 'ADR-20261218233807 amendment 13: vectors of context file chunks and search queries, one signed byte per dimension; lines holds each chunk''s first and last line. apid requests, outboundd fills.';
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_context_embeddings;
DROP TABLE IF EXISTS agent_context_semantic_search;
