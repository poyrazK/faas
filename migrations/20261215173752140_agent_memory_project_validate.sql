-- filename: 20261215173752140_agent_memory_project_validate.sql
-- migration-compat: expand
-- ADR-20261214191500. Acquire the project reference separately to bound lock fanout.
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_memories VALIDATE CONSTRAINT agent_memories_project_id_fkey;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- Validation needs no rollback.
SELECT 1;
