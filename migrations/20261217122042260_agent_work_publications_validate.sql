-- filename: 20261217122042260_agent_work_publications_validate.sql
-- migration-compat: expand
-- ADR-20261215140800. Validate after releasing the exclusive DDL lock.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_queue_calls VALIDATE CONSTRAINT agent_queue_calls_operation_check;

-- +goose Down
SELECT 1;
