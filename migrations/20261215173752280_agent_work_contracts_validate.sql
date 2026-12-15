-- filename: 20261215173752280_agent_work_contracts_validate.sql
-- migration-compat: expand
-- ADR-20261215160800. Validate after the first migration releases its lock.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_queue_calls VALIDATE CONSTRAINT agent_queue_calls_operation_check;

-- +goose Down
SELECT 1;
