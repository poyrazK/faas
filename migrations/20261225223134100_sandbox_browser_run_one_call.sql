-- filename: 20261225223134100_sandbox_browser_run_one_call.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261223230500 §6: a run that opens its own browser session. start_url
-- is the page it starts at, NULL on a run in an open session; closes_session
-- has the session close when the run ends.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS start_url text;
ALTER TABLE sandbox_desktop_runs ADD COLUMN IF NOT EXISTS closes_session boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS closes_session;
ALTER TABLE sandbox_desktop_runs DROP COLUMN IF EXISTS start_url;
