-- filename: 20261215173752220_agent_work_checkpoints_validate.sql
-- migration-compat: expand
-- ADR-20261215113800. Validate after releasing the exclusive DDL lock.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_queue_calls VALIDATE CONSTRAINT agent_queue_calls_operation_check;

-- +goose Down
SELECT 1;
