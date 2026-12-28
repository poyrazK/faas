-- filename: 20261228185438200_sandbox_paused_retention_validate.sql
-- migration-compat: expand

-- ADR-20261227171500: validate the paused retention's range. Every row any
-- release wrote passes: the column is new.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_sessions VALIDATE CONSTRAINT sandbox_sessions_paused_retention_check;

-- +goose Down
SELECT 1;
