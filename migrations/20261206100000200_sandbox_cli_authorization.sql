-- filename: 20261206100000200_sandbox_cli_authorization.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_cli_apps
    ADD COLUMN IF NOT EXISTS issuer_key_id uuid,
    ADD COLUMN IF NOT EXISTS issued_by_account_session boolean NOT NULL DEFAULT false;
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS placed_instance_id text;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS placed_instance_id;
ALTER TABLE sandbox_cli_apps
    DROP COLUMN IF EXISTS issued_by_account_session,
    DROP COLUMN IF EXISTS issuer_key_id;
