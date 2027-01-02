-- filename: 20270102095536300_agent_checkout_branch_swap.sql
-- migration-compat: expand
-- ADR-20261231160000 §1: a run that names a branch has no commit until it
-- starts. agent_runs_checkout_revision_chk replaces the check dropped here.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_checkout_complete_chk;

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- NOT VALID: runs that named a branch may have no commit.
ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_checkout_complete_chk CHECK (
    (checkout_repository IS NULL) = (checkout_commit IS NULL)
    AND (checkout_repository IS NULL) = (checkout_installation_id IS NULL)) NOT VALID;
