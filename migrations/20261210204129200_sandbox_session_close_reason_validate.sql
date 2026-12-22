-- filename: 20261210204129200_sandbox_session_close_reason_validate.sql
-- migration-compat: expand
-- ADR-20261209153953 amendment 1: validates the sandbox_sessions close reason
-- CHECKs added NOT VALID by 20261210204129100. Each step is its own
-- transaction, so the validation scans under a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_close_reason_code_check;

ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_close_reason_message_check;

-- +goose Down
-- A validated CHECK stays; 20261210204129100's down drops it with its column.
SELECT 1;
