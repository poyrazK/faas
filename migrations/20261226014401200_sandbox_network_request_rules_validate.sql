-- filename: 20261226014401200_sandbox_network_request_rules_validate.sql
-- migration-compat: expand
-- ADR-20261226014200: validates the sandbox_sessions request-rules CHECK added
-- NOT VALID by 20261226014401100, in its own step, so the scan runs under a
-- lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_network_request_rules_check;

-- +goose Down
-- A validated CHECK stays; 20261226014401100's down drops it with its column.
SELECT 1;
