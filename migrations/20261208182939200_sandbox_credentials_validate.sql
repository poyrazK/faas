-- filename: 20261208182939200_sandbox_credentials_validate.sql
-- migration-compat: expand
-- ADR-20261208174206 §6: validates the sandbox_sessions credential CHECKs
-- added NOT VALID by 20261208182939100. Each step is its own transaction, so
-- the validation scans under a lock that never blocks writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_credentials_sealed_check;

ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_credentials_check;

-- +goose Down
-- A validated CHECK stays; 20261208182939100's down drops it with its column.
SELECT 1;
