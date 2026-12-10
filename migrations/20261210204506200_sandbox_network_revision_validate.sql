-- filename: 20261210204506200_sandbox_network_revision_validate.sql
-- migration-compat: expand
-- ADR-20261210094342 §3: validates the sandbox_sessions network revision
-- CHECK added NOT VALID by 20261210204506100. Its own transaction, so the
-- validation scans under a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_network_revision_check;

-- +goose Down
-- A validated CHECK stays; 20261210204506100's down drops it with its columns.
SELECT 1;
