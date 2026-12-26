-- filename: 20261226130452318_sandbox_browser_signed_requests.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261226130000: browser_signed_requests says a browser session signs its
-- requests as Gregale's browser. A constant default adds the column without
-- rewriting the table.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_signed_requests boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_signed_requests;
