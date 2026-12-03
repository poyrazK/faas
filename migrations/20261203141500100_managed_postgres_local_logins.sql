-- filename: 20261203141500100_managed_postgres_local_logins.sql
-- migration-compat: expand

-- +goose Up
-- The foreign key locks accounts briefly.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
-- ADR-20261203140817 §2: short-lived logins on a developer database that
-- apid returns once to `gregale dev --local`. apid is the only writer.
-- Passwords and URLs are never stored: the provider identity keys derive
-- from the row id, and revocation repeats them.
CREATE TABLE IF NOT EXISTS managed_postgres_local_logins (
    id            uuid PRIMARY KEY,
    account_id    uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    database_id   uuid NOT NULL,
    app_id        uuid NOT NULL,
    workspace_id  text NOT NULL CHECK (char_length(workspace_id) BETWEEN 1 AND 128),
    actor_user_id uuid,
    state         text NOT NULL CHECK (state IN ('issuing', 'open', 'revoking', 'revoked')),
    expires_at    timestamptz NOT NULL,
    revoked_at    timestamptz,
    retry_at      timestamptz NOT NULL,
    created_at    timestamptz NOT NULL,
    CONSTRAINT managed_postgres_local_logins_expiry_check CHECK (expires_at > created_at),
    CONSTRAINT managed_postgres_local_logins_revoked_check CHECK ((state = 'revoked') = (revoked_at IS NOT NULL))
);
-- +goose StatementEnd
COMMENT ON TABLE managed_postgres_local_logins IS
    'ADR-20261203140817 developer-database logins for gregale dev --local; apid is the only writer; no secrets.';
CREATE INDEX IF NOT EXISTS managed_postgres_local_logins_app_live_idx
    ON managed_postgres_local_logins (account_id, app_id) WHERE state <> 'revoked';
CREATE INDEX IF NOT EXISTS managed_postgres_local_logins_due_idx
    ON managed_postgres_local_logins (retry_at) WHERE state <> 'revoked';

-- +goose Down
DROP TABLE IF EXISTS managed_postgres_local_logins;
