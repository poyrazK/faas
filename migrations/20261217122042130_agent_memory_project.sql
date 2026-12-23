-- filename: 20261217122042130_agent_memory_project.sql
-- migration-compat: expand
-- ADR-20261214191500. Acquire the project reference separately to bound lock fanout.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $project$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='agent_memories'::regclass
                 AND conname='agent_memories_project_id_fkey') THEN
    ALTER TABLE agent_memories ADD CONSTRAINT agent_memories_project_id_fkey
      FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE NOT VALID;
  END IF;
END $project$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_memories DROP CONSTRAINT IF EXISTS agent_memories_project_id_fkey;
