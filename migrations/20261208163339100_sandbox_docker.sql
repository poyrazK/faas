-- filename: 20261208163339100_sandbox_docker.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261207161113 §1: docker says the session starts a Docker Engine
-- before it is ready. A constant default adds the column without rewriting
-- the table; rows older binaries write are sessions without Docker.
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS docker boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS docker;
