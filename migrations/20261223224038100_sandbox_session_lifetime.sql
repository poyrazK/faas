-- filename: 20261223224038100_sandbox_session_lifetime.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261027090013 amendment 2026-12-24: lifetime_sec is the run time a
-- session was admitted with. agentd counts it from the claim that starts the
-- session, so time in the queue no longer shortens the run. NULL is a row
-- admitted before the column, a fork or a session from a checkpoint: its
-- expires_at stays as admitted.
-- A nullable column without a default adds without rewriting the table.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS lifetime_sec integer;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS lifetime_sec;
