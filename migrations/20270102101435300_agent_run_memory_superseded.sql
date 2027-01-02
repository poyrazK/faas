-- filename: 20270102101435300_agent_run_memory_superseded.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261224213000 amendment 8: the fact that this one replaced, with the
-- run that did it (by_run), while that run is the last turn of a conversation.
-- Taking the turn back restores it.
ALTER TABLE agent_run_memories ADD COLUMN IF NOT EXISTS superseded jsonb;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_run_memories DROP COLUMN IF EXISTS superseded;
