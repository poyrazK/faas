-- filename: 20261223130000100_sandbox_private_access.sql
-- migration-compat: expand
-- ADR-20261223130000: the internal apps a sandbox session may call, and the
-- group of sessions it belongs to. Both are fixed when the session is created.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_private_apps (
    sandbox_id uuid NOT NULL REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    environment text NOT NULL CHECK (environment ~ '^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$' AND environment <> 'sandbox'),
    issuer_key_id uuid,
    issued_by_account_session boolean NOT NULL DEFAULT false,
    PRIMARY KEY (sandbox_id, app_id, environment)
);
CREATE INDEX IF NOT EXISTS sandbox_private_apps_app_idx ON sandbox_private_apps (app_id);

CREATE TABLE IF NOT EXISTS sandbox_private_members (
    sandbox_id uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    group_name text NOT NULL CHECK (group_name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    name text NOT NULL CHECK (name ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$')
);
CREATE INDEX IF NOT EXISTS sandbox_private_members_group_idx ON sandbox_private_members (account_id, group_name, name);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_private_members;
DROP TABLE IF EXISTS sandbox_private_apps;
