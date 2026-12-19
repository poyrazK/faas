-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- ADR-20261217191000. Scoped credentials must never resolve as legacy tokens.
CREATE TABLE IF NOT EXISTS outbound_ai_dev_tokens (
    id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    integration_id uuid NOT NULL,
    token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) IN (32,33)),
    name text NOT NULL,
    environment text NOT NULL CHECK (environment IN ('development','production','preview')),
    preview_revision bigint NOT NULL,
    models text[] NOT NULL CHECK (cardinality(models) BETWEEN 1 AND 8),
    budget_millicents bigint NOT NULL CHECK (budget_millicents BETWEEN 1 AND 1000000),
    pilot boolean NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    CHECK (expires_at > created_at),
    CHECK (NOT pilot OR (environment <> 'production' AND budget_millicents <= 10000))
);
CREATE INDEX IF NOT EXISTS outbound_ai_dev_token_scope ON outbound_ai_dev_tokens(account_id,app_id,created_at);

CREATE TABLE IF NOT EXISTS outbound_ai_dev_calls (
    id uuid PRIMARY KEY,
    token_id uuid NOT NULL REFERENCES outbound_ai_dev_tokens(id) ON DELETE CASCADE,
    model text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    reserved_millicents bigint NOT NULL CHECK (reserved_millicents > 0),
    cost_millicents bigint CHECK (cost_millicents >= 0),
    status integer,
    cached boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS outbound_ai_dev_calls_token ON outbound_ai_dev_calls(token_id,created_at);

-- Only a digest and version are kept here. Reviewed synthetic cases live in Git.
CREATE TABLE IF NOT EXISTS outbound_ai_dev_suites (
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL,
    name text NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    digest text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    approved_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id,app_id,name,version)
);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE outbound_ai_dev_suites, outbound_ai_dev_calls, outbound_ai_dev_tokens;
