-- filename: 20261231160000000_agent_checkout_branch.sql
-- migration-compat: expand
-- ADR-20261231160000 §1: a run may name a branch. agentd stores the branch's
-- head as checkout_commit when the run starts.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS checkout_branch text;

-- A checkout has a commit, or a branch that gives it one later.
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_checkout_complete_chk;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_checkout_revision_chk;
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_checkout_revision_chk CHECK (
    (checkout_repository IS NULL) = (checkout_installation_id IS NULL)
    AND (checkout_repository IS NULL) = (checkout_commit IS NULL AND checkout_branch IS NULL)) NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_checkout_revision_chk;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS checkout_branch;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_checkout_complete_chk;
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_checkout_complete_chk CHECK (
    (checkout_repository IS NULL) = (checkout_commit IS NULL)
    AND (checkout_repository IS NULL) = (checkout_installation_id IS NULL)) NOT VALID;
