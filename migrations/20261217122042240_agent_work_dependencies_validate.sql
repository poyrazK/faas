-- filename: 20261217122042240_agent_work_dependencies_validate.sql
-- migration-compat: expand
-- ADR-20261215125900. Validate after the DDL lock is released.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_result_calls VALIDATE CONSTRAINT agent_result_calls_operation_check;

-- +goose Down
SELECT 1;
