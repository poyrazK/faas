-- filename: 20261225213757300_agent_runs_version_fixed.sql
-- migration-compat: expand
-- ADR-20261223120000 §11: runs that a rollout does not compare.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- The caller, an offer or another environment chose the run's version, so a
-- rollout does not compare the run.
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS version_fixed boolean NOT NULL DEFAULT false;
-- The same for the first turn of a conversation.
ALTER TABLE agent_conversations ADD COLUMN IF NOT EXISTS version_fixed boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_conversations DROP COLUMN IF EXISTS version_fixed;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS version_fixed;
