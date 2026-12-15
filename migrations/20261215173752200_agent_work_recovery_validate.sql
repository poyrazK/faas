-- filename: 20261215173752200_agent_work_recovery_validate.sql
-- migration-compat: expand
-- ADR-20261215085200. Validate after releasing the exclusive DDL lock.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_result_calls VALIDATE CONSTRAINT agent_result_calls_operation_check;

-- +goose Down
SELECT 1;
