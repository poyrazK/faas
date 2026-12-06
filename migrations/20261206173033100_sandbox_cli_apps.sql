-- filename: 20261206173033100_sandbox_cli_apps.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_cli_apps (
    sandbox_id uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS sandbox_cli_apps_app_idx ON sandbox_cli_apps (app_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_cli_apps;
