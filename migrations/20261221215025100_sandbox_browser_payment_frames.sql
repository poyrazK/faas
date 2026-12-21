-- filename: 20261221215025100_sandbox_browser_payment_frames.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261128180713 §4: browser_payment_frames says a browser session's
-- agents may type into payment providers' frames; off, they read them but
-- type and select there are refused. A constant default adds the column
-- without rewriting the table.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS browser_payment_frames boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS browser_payment_frames;
